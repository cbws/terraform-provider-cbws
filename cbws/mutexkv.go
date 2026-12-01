package cbws

import "sync"

// mutexKV is a set of mutexes keyed by an arbitrary string, so callers can
// serialise on something finer than "the whole provider" without knowing the
// set of keys ahead of time.
//
// terraform-provider-google carries the same thing as its mutexkv package and
// uses it for exactly this purpose; this is the part of it this provider needs.
//
// Keys are never removed. A key is one short string per policy a configuration
// touches, so the map stays proportional to the configuration rather than to
// the number of operations run against it.
type mutexKV struct {
	lock  sync.Mutex
	store map[string]*sync.Mutex
}

func newMutexKV() *mutexKV {
	return &mutexKV{store: map[string]*sync.Mutex{}}
}

// Lock blocks until the mutex for key is held by the caller.
func (m *mutexKV) Lock(key string) {
	m.get(key).Lock()
}

// Unlock releases the mutex for key. Unlocking a key that is not held panics,
// as it does for any sync.Mutex.
func (m *mutexKV) Unlock(key string) {
	m.get(key).Unlock()
}

// get returns the mutex for key, creating it on first use. The outer lock is
// held only long enough to find or create the inner one, never while it is
// held, so two different keys never wait on each other.
func (m *mutexKV) get(key string) *sync.Mutex {
	m.lock.Lock()
	defer m.lock.Unlock()

	mutex, ok := m.store[key]
	if !ok {
		mutex = &sync.Mutex{}
		m.store[key] = mutex
	}

	return mutex
}
