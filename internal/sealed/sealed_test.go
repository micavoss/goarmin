// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package sealed

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestBox(t *testing.T) {
	dir := t.TempDir()
	a, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(filepath.Join(dir, KeyFile))
	if err != nil || st.Mode().Perm() != 0o600 || st.Size() != 32 {
		t.Fatalf("key file %v %v", st, err)
	}
	s := a.Seal("app-password-1")
	if bytes.Contains(s, []byte("app-password-1")) {
		t.Fatal("the secret is readable in its sealed form")
	}
	if bytes.Equal(s, a.Seal("app-password-1")) {
		t.Fatal("two seals of one secret are equal: no fresh nonce")
	}
	// The same directory opens it again; another key does not.
	b, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if p, err := b.Open(s); err != nil || p != "app-password-1" {
		t.Fatalf("open: %q %v", p, err)
	}
	other, _ := Open(t.TempDir())
	if _, err := other.Open(s); !errors.Is(err, ErrKey) {
		t.Fatalf("another key: %v", err)
	}
	if _, err := a.Open([]byte{1, 2}); !errors.Is(err, ErrKey) {
		t.Fatalf("short: %v", err)
	}
}
