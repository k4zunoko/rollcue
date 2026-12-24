// Package output feeds one long-lived Doubletake stdin or a local dry-run sink.
package output

import (
	"encoding/json"
	"errors"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

func snapshot(path, id string) (*os.File, error) {
	src, err := os.Open(path)
	if err != nil {
		return nil, errors.New("cannot open pairing store")
	}
	defer src.Close()
	b, err := io.ReadAll(io.LimitReader(src, 1<<20+1))
	if err != nil || len(b) > 1<<20 {
		return nil, errors.New("invalid pairing store")
	}
	var records map[string]json.RawMessage
	var cred map[string]any
	if json.Unmarshal(b, &records) != nil || json.Unmarshal(records[id], &cred) != nil {
		return nil, errors.New("no saved device pairing")
	}
	for _, k := range []string{"pairing_id", "ed25519_seed", "ed25519_public", "receiver_ed25519_public"} {
		if s, _ := cred[k].(string); s == "" {
			return nil, errors.New("incomplete device pairing")
		}
	}
	b, err = json.Marshal(map[string]any{id: cred})
	if err != nil {
		return nil, err
	}
	n, err := unix.MemfdCreate("rollcue-pairing", unix.MFD_CLOEXEC|unix.MFD_ALLOW_SEALING)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(n), "pairing")
	if _, err = f.Write(b); err == nil {
		_, err = f.Seek(0, 0)
	}
	if err == nil {
		_, err = unix.FcntlInt(f.Fd(), unix.F_ADD_SEALS, unix.F_SEAL_WRITE|unix.F_SEAL_GROW|unix.F_SEAL_SHRINK|unix.F_SEAL_SEAL)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}
