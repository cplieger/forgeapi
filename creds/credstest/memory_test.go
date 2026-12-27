package credstest_test

import (
	"context"
	"testing"

	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/forgeapi/v3/creds/credstest"
)

func TestMemoryIsAKeeper(t *testing.T) {
	credstest.TestKeeper(t, func(*testing.T) credstest.Subject {
		m := &credstest.Memory{}
		return credstest.Subject{
			Keeper: m,
			Put:    func(_ context.Context, key string, s creds.Stored) error { m.Put(key, s); return nil },
			Remove: func(_ context.Context, key string) error { m.Remove(key); return nil },
			Spoil: func(ctx context.Context, key string) error {
				s, _, err := m.Load(ctx, key)
				m.Put(key, creds.Stored{Binding: s.Binding})
				return err
			},
			FailSaves: func(fail bool) error { m.FailSaves(fail); return nil },
			Reopen:    func() (creds.Keeper, error) { return m, nil },
			Bytes:     func() ([]byte, error) { return nil, nil },
			Close:     func() error { m.Close(); return nil },
		}
	})
}
