package creds_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path/filepath"
	"strconv"
	"sync"

	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/core/filesafe"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/core/sealed"
)

// fileKeeper keeps an app's credentials in one private file, for an app with
// no database. An app with one writes the same two functions over a table:
//
//	SELECT binding, text FROM credentials WHERE key = ?
//	UPDATE credentials SET text = ? WHERE key = ? AND binding = ?
type fileKeeper struct {
	sealer *sealed.Sealer
	lease  *filesafe.Lease
	// save is filesafe.WriteFile, which a test makes fail.
	save func(ctx context.Context, path string, data []byte, opts ...filesafe.WriteOption) (filesafe.Result, error)
	path string
	mu   sync.Mutex
}

// fileRow is one connection's row, its text sealed.
type fileRow struct {
	Text    string `json:"text"`
	Binding int64  `json:"binding"`
}

var (
	errNotDurable = errors.New("the file is not proved durable")
	errDamaged    = errors.New("the file holds no rows")
)

// openFileKeeper opens dir's file as its only writer, until ctx ends.
func openFileKeeper(ctx context.Context, dir string, s *sealed.Sealer) (*fileKeeper, error) {
	root, reach, err := filesafe.OpenPrivateDir(dir)
	if err != nil {
		return nil, err
	}
	if reach != nil {
		slog.Warn("others may reach the folder of the credentials", "reach", reach.String())
	}
	if err := root.Close(); err != nil {
		return nil, err
	}
	lease, err := filesafe.AcquireLease(ctx, filepath.Join(dir, "credentials.lock"))
	if err != nil {
		return nil, err
	}
	return &fileKeeper{sealer: s, lease: lease, save: filesafe.WriteFile, path: filepath.Join(dir, "credentials.json")}, nil
}

func (k *fileKeeper) Close() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.lease == nil {
		return nil
	}
	err := k.lease.Close()
	k.lease = nil
	return err
}

// read answers every row. A missing file has none; one that does not read is
// an error, so the next save never writes over it.
func (k *fileKeeper) read(ctx context.Context) (map[string]fileRow, error) {
	if k.lease == nil {
		return nil, fs.ErrClosed
	}
	rows := map[string]fileRow{}
	data, err := filesafe.ReadBounded(ctx, k.path, 4<<20)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return rows, ctx.Err()
	case err != nil:
		return nil, err
	}
	if err := json.Unmarshal(data, &rows); err != nil {
		return nil, err
	}
	if rows == nil { // a file holding null
		return nil, errDamaged
	}
	return rows, nil
}

func (k *fileKeeper) write(ctx context.Context, rows map[string]fileRow) error {
	data, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	res, err := k.save(ctx, k.path, data, filesafe.WithMode(0o600))
	if err == nil && !res.Durable {
		return errNotDurable
	}
	return err
}

// purpose binds a sealed text to its row, so it opens in no other.
func purpose(key string, binding int64) sealed.Purpose {
	return sealed.Purpose("credential/" + strconv.FormatInt(binding, 10) + "/" + key)
}

func (k *fileKeeper) Load(ctx context.Context, key string) (creds.Stored, bool, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	rows, err := k.read(ctx)
	row, present := rows[key]
	if err != nil || !present {
		return creds.Stored{}, false, err
	}
	out := creds.Stored{Binding: row.Binding}
	if text, _, err := k.sealer.OpenAtRest(purpose(key, row.Binding), row.Text); err == nil {
		out.Text = masked.NewSecret(string(text))
	}
	return out, true, nil
}

func (k *fileKeeper) Update(ctx context.Context, key string, next creds.Stored) (bool, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	rows, err := k.read(ctx)
	if err != nil || rows[key].Binding != next.Binding {
		return false, err
	}
	return true, k.saveRow(ctx, rows, key, next)
}

// Put saves a new connection's credential, or a new one for a saved
// connection. A real app also saves the connection itself here.
func (k *fileKeeper) Put(ctx context.Context, key string, s creds.Stored) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	rows, err := k.read(ctx)
	if err != nil {
		return err
	}
	return k.saveRow(ctx, rows, key, s)
}

func (k *fileKeeper) saveRow(ctx context.Context, rows map[string]fileRow, key string, s creds.Stored) error {
	text, err := k.sealer.SealAtRest(purpose(key, s.Binding), []byte(s.Text.Reveal()))
	if err != nil {
		return err
	}
	rows[key] = fileRow{Text: text, Binding: s.Binding}
	return k.write(ctx, rows)
}

func (k *fileKeeper) Remove(ctx context.Context, key string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	rows, err := k.read(ctx)
	if err != nil {
		return err
	}
	delete(rows, key)
	return k.write(ctx, rows)
}

// ExampleKeeper keeps credentials in one sealed file. It has no Output
// comment, so the toolchain compiles it and does not run it.
func ExampleKeeper() {
	ctx := context.Background()
	keys, err := sealed.OpenKeyFile(ctx, "/var/lib/example/keys/sealing.key")
	if err != nil {
		fmt.Println(err)
		return
	}
	defer keys.Close()
	k, err := openFileKeeper(ctx, "/var/lib/example/credentials", keys.Sealer())
	if err != nil {
		fmt.Println(err)
		return
	}
	defer k.Close()
	custody := creds.NewCustody(k) // one for the life of the process
	defer func() { fmt.Println(custody.Shutdown(ctx)) }()
}
