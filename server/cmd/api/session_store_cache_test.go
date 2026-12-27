package main

import (
	"bytes"
	"igloo/cmd/internal/must"
	"strconv"
	"testing"
	"time"

	"github.com/alexedwards/scs/v2"
)

// countingStore records how often the decorated store is reached so the tests
// can tell a cache hit from a database read.
type countingStore struct {
	data    map[string][]byte
	finds   int
	deletes int
	// Runs once a Find has read its row, before it returns.
	afterFind func()
	// Runs before a Commit or Delete changes the row.
	beforeWrite func()
}

func newCountingStore() *countingStore {
	return &countingStore{data: make(map[string][]byte)}
}

func (s *countingStore) Find(token string) ([]byte, bool, error) {
	s.finds++
	data, found := s.data[token]
	if s.afterFind != nil {
		s.afterFind()
	}
	return data, found, nil
}

func (s *countingStore) Commit(token string, b []byte, expiry time.Time) error {
	s.runBeforeWrite()
	s.data[token] = b
	return nil
}

func (s *countingStore) Delete(token string) error {
	s.deletes++
	s.runBeforeWrite()
	delete(s.data, token)
	return nil
}

func (s *countingStore) runBeforeWrite() {
	if s.beforeWrite != nil {
		s.beforeWrite()
	}
}

func TestCachedSessionStoreServesRepeatedFindsFromMemory(t *testing.T) {
	backing := newCountingStore()
	backing.data["token"] = []byte("session")
	store := newCachedSessionStore(backing)

	for i := 0; i < 3; i++ {
		data, found, err := store.Find("token")
		if err != nil {
			t.Fatalf("find %d: %v", i, err)
		}
		if !found {
			t.Fatalf("find %d did not find the session", i)
		}
		if !bytes.Equal(data, []byte("session")) {
			t.Fatalf("find %d returned %q", i, data)
		}
	}

	if backing.finds != 1 {
		t.Errorf("store reads = %d, want 1", backing.finds)
	}
}

func TestCachedSessionStoreDoesNotCacheMissingSessions(t *testing.T) {
	backing := newCountingStore()
	store := newCachedSessionStore(backing)

	for i := 0; i < 2; i++ {
		_, found, err := store.Find("absent")
		if err != nil {
			t.Fatalf("find %d: %v", i, err)
		}
		if found {
			t.Fatalf("find %d reported a session that does not exist", i)
		}
	}

	// A negative result must keep reaching the store, otherwise a session
	// committed elsewhere in the same window would stay invisible.
	if backing.finds != 2 {
		t.Errorf("store reads = %d, want 2", backing.finds)
	}
}

func TestCachedSessionStoreCommitReplacesTheCachedSession(t *testing.T) {
	backing := newCountingStore()
	backing.data["token"] = []byte("old")
	store := newCachedSessionStore(backing)
	_, _, err := store.Find("token")
	must.NoErr(t, err, "warm find")

	err = store.Commit("token", []byte("fresh"), time.Now().Add(time.Hour))
	must.NoErr(t, err, "commit")

	data, found, err := store.Find("token")
	must.NoErr(t, err, "find")
	if !found || !bytes.Equal(data, []byte("fresh")) {
		t.Fatalf("find returned (%q, %t), want the committed data", data, found)
	}
}

func TestCachedSessionStoreDeleteInvalidatesImmediately(t *testing.T) {
	backing := newCountingStore()
	backing.data["token"] = []byte("session")
	store := newCachedSessionStore(backing)

	_, _, err := store.Find("token")
	must.NoErr(t, err, "warm find")

	err = store.Delete("token")
	must.NoErr(t, err, "delete")

	_, found, err := store.Find("token")
	must.NoErr(t, err, "find after delete")
	if found {
		t.Error("a destroyed session was still served from the cache")
	}
	if backing.deletes != 1 {
		t.Errorf("store deletes = %d, want 1", backing.deletes)
	}
}

// A request that read the row just before a logout or a new version must not
// put it back in the cache after.
func TestCachedSessionStoreDoesNotCacheAReadThatRacedAWrite(t *testing.T) {
	writes := map[string]struct {
		write func(store *cachedSessionStore) error
		want  string
	}{
		"delete": {write: func(store *cachedSessionStore) error { return store.Delete("token") }},
		"commit": {
			write: func(store *cachedSessionStore) error {
				return store.Commit("token", []byte("new"), time.Now().Add(time.Hour))
			},
			want: "new",
		},
	}
	for name, tc := range writes {
		t.Run(name+" after the read", func(t *testing.T) {
			backing := newCountingStore()
			backing.data["token"] = []byte("old")
			store := newCachedSessionStore(backing)
			backing.afterFind = func() {
				backing.afterFind = nil
				err := tc.write(store)
				must.NoErr(t, err, name)
			}

			_, _, err := store.Find("token")
			must.NoErr(t, err, "racing find")
			data, found, err := store.Find("token")
			must.NoErr(t, err, "find after the write")
			if string(data) != tc.want || found != (tc.want != "") {
				t.Fatalf("find after the write = (%q, %t), want %q", data, found, tc.want)
			}
		})
		t.Run(name+" with the read before the store changes", func(t *testing.T) {
			backing := newCountingStore()
			backing.data["token"] = []byte("old")
			store := newCachedSessionStore(backing)
			backing.beforeWrite = func() {
				_, _, err := store.Find("token")
				must.NoErr(t, err, "racing find")
			}

			err := tc.write(store)
			must.NoErr(t, err, name)
			data, found, err := store.Find("token")
			must.NoErr(t, err, "find after the write")
			if string(data) != tc.want || found != (tc.want != "") {
				t.Fatalf("find after the write = (%q, %t), want %q", data, found, tc.want)
			}
		})
	}
}

func encodedTestSession(t testing.TB, userID int64) ([]byte, time.Time) {
	t.Helper()

	deadline := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	b, err := scs.GobCodec{}.Encode(deadline, map[string]any{cookieUserID: userID, cookieSessionVersion: int64(3)})
	must.NoErr(t, err, "encode session")
	return b, deadline
}

func TestMemoSessionCodecDecodesLikeGob(t *testing.T) {
	codec := newMemoSessionCodec()
	b, deadline := encodedTestSession(t, 7)

	for i := 0; i < 3; i++ {
		gotDeadline, values, err := codec.Decode(b)
		if err != nil {
			t.Fatalf("decode %d: %v", i, err)
		}
		if !gotDeadline.Equal(deadline) {
			t.Errorf("decode %d deadline = %v, want %v", i, gotDeadline, deadline)
		}
		userID, _ := values[cookieUserID].(int64)
		version, _ := values[cookieSessionVersion].(int64)
		if userID != 7 || version != 3 || len(values) != 2 {
			t.Errorf("decode %d values = %v", i, values)
		}

		// scs writes into the map it is handed, on logout and on a password
		// change, so one request's map must never reach the next.
		values[cookieUserID] = int64(99)
		delete(values, cookieSessionVersion)
	}
}

func TestMemoSessionCodecRejectsCorruptData(t *testing.T) {
	codec := newMemoSessionCodec()

	for i := 0; i < 2; i++ {
		_, _, err := codec.Decode([]byte("not gob"))
		if err == nil {
			t.Fatalf("decode %d accepted corrupt session data", i)
		}
	}
}

func TestMemoSessionCodecStaysBounded(t *testing.T) {
	codec := newMemoSessionCodec()

	for i := 0; i < sessionCodecMemoMax+10; i++ {
		b, _ := encodedTestSession(t, int64(i))
		_, _, err := codec.Decode(b)
		if err != nil {
			t.Fatalf("decode %d: %v", i, err)
		}
	}

	if len(codec.decoded) > sessionCodecMemoMax {
		t.Errorf("memo holds %d sessions, want at most %d", len(codec.decoded), sessionCodecMemoMax)
	}

	b, _ := encodedTestSession(t, 5)
	_, values, err := codec.Decode(b)
	must.NoErr(t, err, "decode after the memo was cleared")
	userID, _ := values[cookieUserID].(int64)
	if userID != 5 {
		t.Errorf("user id after the memo was cleared = %d, want 5", userID)
	}
}

func BenchmarkSessionDecode(b *testing.B) {
	data, _ := encodedTestSession(b, 7)
	codecs := map[string]scs.Codec{"gob": scs.GobCodec{}, "memo": newMemoSessionCodec()}

	for _, name := range []string{"gob", "memo"} {
		codec := codecs[name]
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				_, values, err := codec.Decode(data)
				if err != nil || len(values) != 2 {
					b.Fatal(strconv.Itoa(len(values)), err)
				}
			}
		})
	}
}
