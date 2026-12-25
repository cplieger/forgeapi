package creds

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/credfile"
)

// The floor's five shapes: an empty floor, a first commit's reservation, a
// create reserved, its removal reserved, and a reset reserved. Store bytes 1
// to 16, the reset's 17 to 32; d1 and d2 are two row digests.
const (
	floorEmpty     = `{"format":4,"settled":null,"pending":null}`
	floorFirst     = `{"format":4,"settled":null,"pending":{"over":"dCNOmK_nSY-12vHzasLXiswzlGT5UHA7jAGYkvmCuQs","store":"AQIDBAUGBwgJCgsMDQ4PEA","reset":true,"key":"","gen":null,"next_binding":1}}`
	floorCreate    = `{"format":4,"settled":{"store":"AQIDBAUGBwgJCgsMDQ4PEA","next_binding":1,"keys":{}},"pending":{"over":"_Czk-MIIv_KtkfbpXRqe0cq44baRFb06bEEp08yS3Mg","store":"AQIDBAUGBwgJCgsMDQ4PEA","reset":false,"key":"github","gen":{"binding":1,"revision":1,"absent":false,"digest":"luMFEVAIm_qfNWTiqUxi7U6VYXRANgapFHcSDS7QaJU"},"next_binding":2}}`
	floorRemove    = `{"format":4,"settled":{"store":"AQIDBAUGBwgJCgsMDQ4PEA","next_binding":2,"keys":{"github":{"binding":1,"revision":1,"absent":false,"digest":"luMFEVAIm_qfNWTiqUxi7U6VYXRANgapFHcSDS7QaJU"}}},"pending":{"over":"FpJJEyGaq8yxLVF3Irj_mdwx4HDJuy8suINMWmx_fnE","store":"AQIDBAUGBwgJCgsMDQ4PEA","reset":false,"key":"github","gen":{"binding":1,"revision":0,"absent":true,"digest":"OfgmxtJv1CxH3o7u_AS87Xxe3OMhu7YVLX-1Jc2TTIQ"},"next_binding":2}}`
	floorReset     = `{"format":4,"settled":{"store":"AQIDBAUGBwgJCgsMDQ4PEA","next_binding":2,"keys":{"github":{"binding":1,"revision":0,"absent":true,"digest":"OfgmxtJv1CxH3o7u_AS87Xxe3OMhu7YVLX-1Jc2TTIQ"}}},"pending":{"over":"RsAhVSmoIeR6n9tEwhFZk3hxjm1GyAogQSDW3CfomiQ","store":"ERITFBUWFxgZGhscHR4fIA","reset":true,"key":"","gen":null,"next_binding":1}}`
	floorRowDigest = "luMFEVAIm_qfNWTiqUxi7U6VYXRANgapFHcSDS7QaJU"
)

func floorDir(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "floor")
}

func openFloor(t *testing.T, dir string) *FileFloor {
	t.Helper()
	f, err := OpenFileFloor(dir)
	if err != nil {
		t.Fatalf("Setup: OpenFileFloor = %v", err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func floorBytes(t *testing.T, dir string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, floorFileName))
	if err != nil {
		t.Fatalf("Setup: read floor: %v", err)
	}
	return string(b)
}

func putFloor(t *testing.T, dir, data string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, floorFileName), []byte(data), 0o600); err != nil {
		t.Fatalf("Setup: %v", err)
	}
}

func digestOf(t *testing.T, s string) [32]byte {
	t.Helper()
	b, err := b64.DecodeString(s)
	if err != nil || len(b) != 32 {
		t.Fatalf("Setup: digest %q: %v", s, err)
	}
	return [32]byte(b)
}

func counting(n int) (id [16]byte) {
	for i := range id {
		id[i] = byte(n + i)
	}
	return id
}

func TestTheFloorFileShapes(t *testing.T) {
	dir := floorDir(t)
	f := openFloor(t, dir)
	store, fresh := counting(1), counting(17)
	d2 := digestOf(t, "OfgmxtJv1CxH3o7u_AS87Xxe3OMhu7YVLX-1Jc2TTIQ")

	first := Step{Over: overOf(&Generations{}), Store: store, Reset: true, NextBinding: 1}
	settledFirst := Generations{Store: store, NextBinding: 1, Keys: map[string]Gen{}}
	create := Step{Over: overOf(&settledFirst), Store: store, Key: "github", Gen: Gen{Binding: 1, Revision: 1, Digest: digestOf(t, floorRowDigest)}, NextBinding: 2}
	settledCreate := settledFirst.apply(&create)
	remove := Step{Over: overOf(&settledCreate), Store: store, Key: "github", Gen: Gen{Binding: 1, Absent: true, Digest: d2}, NextBinding: 2}
	settledRemove := settledCreate.apply(&remove)
	reset := Step{Over: overOf(&settledRemove), Store: fresh, Reset: true, NextBinding: 1}

	steps := []struct {
		do   func() error
		name string
		want string
	}{
		{func() error { return nil }, "the_empty_floor", floorEmpty},
		{func() error { return f.Reserve(first) }, "a_first_commit_reserved", floorFirst},
		{func() error { return errors.Join(f.Settle(first), f.Reserve(create)) }, "a_create_reserved", floorCreate},
		{func() error { return errors.Join(f.Settle(create), f.Reserve(remove)) }, "a_removal_reserved", floorRemove},
		{func() error { return errors.Join(f.Settle(remove), f.Reserve(reset)) }, "a_reset_reserved", floorReset},
	}
	for _, step := range steps {
		if err := step.do(); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		t.Run(step.name, func(t *testing.T) {
			if got := floorBytes(t, dir); got != step.want {
				t.Errorf("floor file =\n%s\nwant\n%s", got, step.want)
			}
			want, err := f.Load()
			if err != nil {
				t.Fatalf("Load = %v", err)
			}
			again, err := OpenFileFloor(dir)
			if err != nil {
				t.Fatalf("second OpenFileFloor = %v", err)
			}
			defer again.Close()
			got, err := again.Load()
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("second floor Load = %+v, %v, want %+v", got, err, want)
			}
			if b := string(encodeFloor(&got)); b != step.want {
				t.Errorf("re-encoded = %s", b)
			}
		})
	}
	if err := f.Settle(reset); err != nil {
		t.Fatalf("Settle(reset) = %v", err)
	}
	if got, want := floorBytes(t, dir), `{"format":4,"settled":{"store":"ERITFBUWFxgZGhscHR4fIA","next_binding":1,"keys":{}},"pending":null}`; got != want {
		t.Errorf("after the reset settled = %s, want %s", got, want)
	}
}

func TestTheFloorDecoderRefuses(t *testing.T) {
	cases := []struct {
		name, data string
	}{
		{"no_format", `{"settled":null,"pending":null}`},
		{"another_format", strings.Replace(floorEmpty, `"format":4`, `"format":5`, 1)},
		{"a_zero_store", `{"format":4,"settled":{"store":"AAAAAAAAAAAAAAAAAAAAAA","next_binding":1,"keys":{}},"pending":null}`},
		{"next_binding_0_in_settled", strings.Replace(floorRemove, `"next_binding":2,"keys"`, `"next_binding":0,"keys"`, 1)},
		{"a_record_gen_at_revision_0", strings.Replace(floorRemove, `"revision":1,"absent":false`, `"revision":0,"absent":false`, 1)},
		{"a_tombstone_at_revision_1", strings.Replace(floorReset, `"revision":0,"absent":true`, `"revision":1,"absent":true`, 1)},
		{"a_reset_step_carrying_a_key", strings.Replace(floorFirst, `"key":""`, `"key":"github"`, 1)},
		{"a_reset_step_carrying_a_gen", strings.Replace(floorFirst, `"gen":null`, `"gen":{"binding":1,"revision":1,"absent":false,"digest":"`+floorRowDigest+`"}`, 1)},
		{"a_key_step_with_gen_null", strings.Replace(floorCreate, `"gen":{"binding":1,"revision":1,"absent":false,"digest":"`+floorRowDigest+`"}`, `"gen":null`, 1)},
		{"an_over_of_31_bytes", strings.Replace(floorFirst, "dCNOmK_nSY-12vHzasLXiswzlGT5UHA7jAGYkvmCuQs", b64.EncodeToString(make([]byte, 31)), 1)},
		{"padded_base64url", strings.Replace(floorCreate, `"store":"AQIDBAUGBwgJCgsMDQ4PEA",`, `"store":"AQIDBAUGBwgJCgsMDQ4PEA==",`, 1)},
		{"members_out_of_order", `{"settled":null,"format":4,"pending":null}`},
		{"whitespace", `{"format":4, "settled":null,"pending":null}`},
		{"a_trailing_value", floorEmpty + `{}`},
		{"a_duplicate_member", `{"format":4,"settled":null,"settled":null,"pending":null}`},
		{"an_unknown_member", `{"format":4,"settled":null,"pending":null,"more":1}`},
		{"keys_out_of_order", `{"format":4,"settled":{"store":"AQIDBAUGBwgJCgsMDQ4PEA","next_binding":3,"keys":{"b":{"binding":1,"revision":1,"absent":false,"digest":"` + floorRowDigest + `"},"a":{"binding":2,"revision":1,"absent":false,"digest":"` + floorRowDigest + `"}}},"pending":null}`},
		{"a_binding_drawn_twice", `{"format":4,"settled":{"store":"AQIDBAUGBwgJCgsMDQ4PEA","next_binding":3,"keys":{"a":{"binding":1,"revision":1,"absent":false,"digest":"` + floorRowDigest + `"},"b":{"binding":1,"revision":1,"absent":false,"digest":"` + floorRowDigest + `"}}},"pending":null}`},
		{"a_binding_at_next_binding", strings.Replace(floorRemove, `"next_binding":2,"keys"`, `"next_binding":1,"keys"`, 1)},
		{"a_key_step_over_the_empty_state", strings.Replace(floorCreate, `"settled":{"store":"AQIDBAUGBwgJCgsMDQ4PEA","next_binding":1,"keys":{}}`, `"settled":null`, 1)},
		{"a_key_step_of_another_store", strings.Replace(floorRemove, `"store":"AQIDBAUGBwgJCgsMDQ4PEA","reset":false`, `"store":"ERITFBUWFxgZGhscHR4fIA","reset":false`, 1)},
		{"a_reset_to_the_settled_store", strings.Replace(floorReset, `"store":"ERITFBUWFxgZGhscHR4fIA"`, `"store":"AQIDBAUGBwgJCgsMDQ4PEA"`, 1)},
		{"a_step_next_binding_at_its_binding", strings.Replace(floorRemove, `"digest":"OfgmxtJv1CxH3o7u_AS87Xxe3OMhu7YVLX-1Jc2TTIQ"},"next_binding":2`, `"digest":"OfgmxtJv1CxH3o7u_AS87Xxe3OMhu7YVLX-1Jc2TTIQ"},"next_binding":1`, 1)},
		{"a_counter_past_2_53", strings.Replace(floorRemove, `"next_binding":2,"keys"`, `"next_binding":9007199254740992,"keys"`, 1)},
		{"a_trailing_newline", floorEmpty + "\n"},
		{"empty", ``},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := floorDir(t)
			putFloor(t, dir, c.data)
			f, err := OpenFileFloor(dir)
			if !errors.Is(err, ErrFloorFailed) || f != nil {
				t.Errorf("OpenFileFloor = %v, %v, want ErrFloorFailed", f, err)
			}
			if got := floorBytes(t, dir); got != c.data {
				t.Errorf("file rewritten to %s", got)
			}
		})
	}
	t.Run("a_file_spoiled_under_an_open_floor", func(t *testing.T) {
		dir := floorDir(t)
		f := openFloor(t, dir)
		putFloor(t, dir, `{"format":4}`)
		if _, err := f.Load(); !errors.Is(err, ErrFloorFailed) {
			t.Errorf("Load = %v, want ErrFloorFailed", err)
		}
		if err := f.Reserve(Step{Over: overOf(&Generations{}), Store: counting(1), Reset: true, NextBinding: 1}); !errors.Is(err, ErrFloorFailed) {
			t.Errorf("Reserve = %v, want ErrFloorFailed", err)
		}
		if got := floorBytes(t, dir); got != `{"format":4}` {
			t.Errorf("file rewritten to %s", got)
		}
	})
}

func TestReserveOverAnotherStateIsSuperseded(t *testing.T) {
	store := counting(1)
	first := Step{Over: overOf(&Generations{}), Store: store, Reset: true, NextBinding: 1}
	settled := Generations{Store: store, NextBinding: 1, Keys: map[string]Gen{}}
	create := Step{Over: overOf(&settled), Store: store, Key: "github", Gen: Gen{Binding: 1, Revision: 1, Digest: [32]byte{1}}, NextBinding: 2}

	t.Run("a_reserve_over_another_settled_state", func(t *testing.T) {
		dir := floorDir(t)
		f := openFloor(t, dir)
		stale := first
		stale.Over = overOf(&settled)
		if err := f.Reserve(stale); !errors.Is(err, ErrFloorSuperseded) {
			t.Errorf("Reserve = %v, want ErrFloorSuperseded", err)
		}
		if got := floorBytes(t, dir); got != floorEmpty {
			t.Errorf("floor = %s", got)
		}
	})
	t.Run("a_settle_or_abandon_of_another_step", func(t *testing.T) {
		dir := floorDir(t)
		f := openFloor(t, dir)
		if err := f.Reserve(first); err != nil {
			t.Fatalf("Reserve = %v", err)
		}
		other := first
		other.Store = counting(40)
		if err := f.Settle(other); !errors.Is(err, ErrFloorSuperseded) {
			t.Errorf("Settle = %v, want ErrFloorSuperseded", err)
		}
		if err := f.Abandon(other); !errors.Is(err, ErrFloorSuperseded) {
			t.Errorf("Abandon = %v, want ErrFloorSuperseded", err)
		}
		if got := floorBytes(t, dir); got != floorFirst {
			t.Errorf("floor = %s", got)
		}
	})
	t.Run("a_step_abandoned_then_settled", func(t *testing.T) {
		f := openFloor(t, floorDir(t))
		if err := errors.Join(f.Reserve(first), f.Abandon(first)); err != nil {
			t.Fatalf("Reserve, Abandon = %v", err)
		}
		if err := f.Settle(first); !errors.Is(err, ErrFloorSuperseded) {
			t.Errorf("Settle after Abandon = %v, want ErrFloorSuperseded", err)
		}
		if err := f.Abandon(first); err != nil {
			t.Errorf("Abandon with nothing pending = %v, want nil", err)
		}
	})
	t.Run("a_settle_moves_the_state_past_a_later_reserve", func(t *testing.T) {
		f := openFloor(t, floorDir(t))
		if err := errors.Join(f.Reserve(first), f.Settle(first), f.Reserve(create), f.Settle(create)); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		if err := f.Reserve(create); !errors.Is(err, ErrFloorSuperseded) {
			t.Errorf("Reserve over the state it left = %v, want ErrFloorSuperseded", err)
		}
	})
	t.Run("a_pending_step_replaced_over_the_same_state", func(t *testing.T) {
		dir := floorDir(t)
		f := openFloor(t, dir)
		again := first
		again.Store = counting(40)
		if err := errors.Join(f.Reserve(first), f.Reserve(again)); err != nil {
			t.Fatalf("Reserve twice = %v", err)
		}
		got, err := f.Load()
		if err != nil || got.Pending == nil || *got.Pending != again {
			t.Errorf("Load = %+v, %v, want the second step pending", got, err)
		}
	})
	t.Run("a_settle_retried_after_it_applied", func(t *testing.T) {
		dir := floorDir(t)
		f := openFloor(t, dir)
		if err := errors.Join(f.Reserve(first), f.Settle(first)); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		writes := 0
		swapPublish(t, func(real publishFunc) publishFunc {
			return func(lease *credfile.Lease, name string, data []byte, maxBytes int64) (credfile.Outcome, error) {
				writes++
				return real(lease, name, data, maxBytes)
			}
		})
		before := floorBytes(t, dir)
		if err := f.Settle(first); err != nil {
			t.Errorf("Settle again = %v, want nil", err)
		}
		if writes != 1 || floorBytes(t, dir) != before {
			t.Errorf("writes = %d, floor changed = %v; want the same bytes written once", writes, floorBytes(t, dir) != before)
		}
		swapPublish(t, notDurable)
		if err := f.Settle(first); !errors.Is(err, ErrFloorFailed) {
			t.Errorf("Settle again on a medium that does not flush = %v, want ErrFloorFailed", err)
		}
	})
	t.Run("an_invalid_step", func(t *testing.T) {
		f := openFloor(t, floorDir(t))
		bad := first
		bad.NextBinding = 2
		if err := f.Reserve(bad); !errors.Is(err, ErrFloorFailed) {
			t.Errorf("Reserve = %v, want ErrFloorFailed", err)
		}
	})
}

func TestAFloorWriteIsDurableOrRefused(t *testing.T) {
	store := counting(1)
	first := Step{Over: overOf(&Generations{}), Store: store, Reset: true, NextBinding: 1}
	t.Run("a_write_not_proved_durable", func(t *testing.T) {
		f := openFloor(t, floorDir(t))
		swapPublish(t, notDurable)
		if err := f.Reserve(first); !errors.Is(err, ErrFloorFailed) {
			t.Errorf("Reserve = %v, want ErrFloorFailed", err)
		}
	})
	t.Run("an_unknown_rename_that_landed", func(t *testing.T) {
		dir := floorDir(t)
		f := openFloor(t, dir)
		once(t, renameUnknown(true))
		if err := f.Reserve(first); err != nil {
			t.Errorf("Reserve = %v, want nil", err)
		}
		if got := floorBytes(t, dir); got != floorFirst {
			t.Errorf("floor = %s", got)
		}
	})
	t.Run("an_unknown_rename_that_did_not_land", func(t *testing.T) {
		dir := floorDir(t)
		f := openFloor(t, dir)
		once(t, renameUnknown(false))
		if err := f.Reserve(first); !errors.Is(err, ErrFloorFailed) {
			t.Errorf("Reserve = %v, want ErrFloorFailed", err)
		}
		if got := floorBytes(t, dir); got != floorEmpty {
			t.Errorf("floor = %s", got)
		}
	})
	t.Run("a_closed_floor", func(t *testing.T) {
		f, err := OpenFileFloor(floorDir(t))
		if err != nil {
			t.Fatalf("Setup: %v", err)
		}
		if err := f.Close(); err != nil {
			t.Fatalf("Close = %v", err)
		}
		if _, err := f.Load(); !errors.Is(err, ErrClosed) {
			t.Errorf("Load = %v, want ErrClosed", err)
		}
		if err := f.Close(); !errors.Is(err, ErrClosed) {
			t.Errorf("Close again = %v, want ErrClosed", err)
		}
	})
	t.Run("a_directory_others_can_reach", func(t *testing.T) {
		dir := floorDir(t)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatalf("Setup: %v", err)
		}
		f, err := OpenFileFloor(dir)
		if err != nil {
			t.Fatalf("OpenFileFloor = %v, want the floor", err)
		}
		if err := f.Close(); err != nil {
			t.Errorf("Close = %v", err)
		}
	})
}

func TestTheFloorRefusesAKeyPastItsCap(t *testing.T) {
	store := counting(1)
	keyOf := func(i int) string { return fmt.Sprintf("%05d", i) + strings.Repeat("k", maxKeyBytes-5) }
	gen := func(i int) Gen { return Gen{Binding: uint64(i) + 1, Revision: 1, Digest: [32]byte{1}} }
	settledOf := func(n int) Generations {
		g := Generations{Store: store, NextBinding: uint64(n) + 1, Keys: make(map[string]Gen, n)}
		for i := range n {
			g.Keys[keyOf(i)] = gen(i)
		}
		return g
	}
	one, two := settledOf(1), settledOf(2)
	base := worstFloorBytes(&one, keyOf(1))
	per := worstFloorBytes(&two, keyOf(2)) - base
	// n keys held: the most a floor admits, so key n is refused.
	n := 2 + (maxFloorBytes-base)/per
	settled := settledOf(n)
	if worstFloorBytes(&settled, keyOf(n)) <= maxFloorBytes || worstFloorBytes(&settled, keyOf(n-1)) > maxFloorBytes {
		t.Fatalf("Setup: %d keys do not sit at the cap", n)
	}
	dir := floorDir(t)
	putFloor(t, dir, string(encodeFloor(&FloorState{Settled: settled})))
	f := openFloor(t, dir)
	before := floorBytes(t, dir)

	added := Step{Over: overOf(&settled), Store: store, Key: keyOf(n), Gen: Gen{Binding: uint64(n) + 1, Revision: 1, Digest: [32]byte{2}}, NextBinding: uint64(n) + 2}
	if err := f.Reserve(added); !errors.Is(err, ErrStoreFull) {
		t.Errorf("Reserve adding a key = %v, want ErrStoreFull", err)
	}
	if floorBytes(t, dir) != before {
		t.Errorf("the floor changed on a refused Reserve")
	}
	held := Step{Over: overOf(&settled), Store: store, Key: keyOf(0), Gen: Gen{Binding: 1, Revision: 2, Digest: [32]byte{3}}, NextBinding: uint64(n) + 1}
	if err := f.Reserve(held); err != nil {
		t.Errorf("Reserve of a key it holds = %v, want nil", err)
	}
	if err := f.Settle(held); err != nil {
		t.Errorf("Settle of a key it holds = %v, want nil", err)
	}
}

func TestOverNamesTheCanonicalBytes(t *testing.T) {
	if got, want := overOf(&Generations{}), digestOf(t, "dCNOmK_nSY-12vHzasLXiswzlGT5UHA7jAGYkvmCuQs"); got != want {
		t.Errorf("over the empty state = %x, want the digest of null", got)
	}
	g := Generations{Store: counting(1), NextBinding: 1, Keys: map[string]Gen{}}
	if got, want := overOf(&g), digestOf(t, "_Czk-MIIv_KtkfbpXRqe0cq44baRFb06bEEp08yS3Mg"); got != want {
		t.Errorf("over a reset state = %x", got)
	}
}

// swapDirectory moves the store at path aside and puts a copy of the file
// it held at snapshot time at the path, as an operator restoring a
// directory under a running writer would.
func swapDirectory(t *testing.T, path string, snapshot []byte) {
	t.Helper()
	if err := os.Rename(path, path+".aside"); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	putFile(t, path, snapshot)
}

func TestTheFloorFencesASupersededWriter(t *testing.T) {
	t.Run("the_successor_abandons_the_old_writers_step", func(t *testing.T) {
		path, fdir := storeDir(t), floorDir(t)
		old := newFaultFloor(t, fdir)
		w := openFloored(t, path, old)
		made := mustCreate(t, w, "k", 0, storeRecord(t, "token"))
		var snapshot []byte
		var successor *FileStore
		old.beforeReserve = func() { snapshot = fileOf(t, path) }
		old.beforeSettle = func() {
			swapDirectory(t, path, snapshot)
			successor = openFloored(t, path, openFloor(t, fdir))
		}

		_, ok, err := w.Replace("k", made, withSettings(t, made, `{"slot":2}`))
		if !errors.Is(err, ErrNotAcknowledged) || !errors.Is(err, ErrWriterLost) || !errors.Is(err, ErrFloorSuperseded) || !ok {
			t.Errorf("the old writer's Replace = %v, %v, want ErrNotAcknowledged carrying ErrWriterLost and ErrFloorSuperseded", ok, err)
		}
		if _, err := w.Load("k"); !errors.Is(err, ErrWriterLost) {
			t.Errorf("the old writer's next Load = %v, want ErrWriterLost", err)
		}
		fs := settledOf(t, old)
		if fs.Pending != nil || fs.Settled.Keys["k"].Revision != 1 {
			t.Errorf("the floor holds %+v, want the successor's state", fs)
		}
		if e := mustLoad(t, successor, "k"); !e.Record.Equal(&made) {
			t.Errorf("the successor's Load = %+v, want the record before the old writer's Replace", e.Record)
		}
	})
	t.Run("the_successor_commits_first", func(t *testing.T) {
		path, fdir := storeDir(t), floorDir(t)
		old := newFaultFloor(t, fdir)
		w := openFloored(t, path, old)
		made := mustCreate(t, w, "k", 0, storeRecord(t, "token"))
		var successor *FileStore
		var asideBefore []byte
		old.beforeReserve = func() {
			swapDirectory(t, path, fileOf(t, path))
			asideBefore = fileOf(t, path+".aside")
			successor = openFloored(t, path, openFloor(t, fdir))
			mustCreate(t, successor, "j", 0, storeRecord(t, "token"))
		}

		if _, ok, err := w.Replace("k", made, withSettings(t, made, `{"slot":2}`)); !errors.Is(err, ErrWriterLost) || !errors.Is(err, ErrFloorSuperseded) || ok {
			t.Errorf("the old writer's Replace = %v, %v, want ErrWriterLost carrying ErrFloorSuperseded", ok, err)
		}
		assertUnchanged(t, path+".aside", asideBefore)
		fs := settledOf(t, old)
		if fs.Pending != nil || fs.Settled.Keys["j"].Binding == 0 || fs.Settled.Keys["k"].Revision != 1 {
			t.Errorf("the floor holds %+v, want the successor's commit", fs)
		}
		if e := mustLoad(t, successor, "k"); !e.Record.Equal(&made) {
			t.Errorf("the successor's Load = %+v", e.Record)
		}
	})
}
