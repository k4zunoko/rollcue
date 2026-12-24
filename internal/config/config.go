// Package config keeps machine-specific paths outside the repository.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

type Config struct {
	Doubletake  string `json:"doubletake"`
	Target      string `json:"target"`
	DeviceID    string `json:"device_id"`
	Credentials string `json:"credentials"`
	Node        string `json:"node"`
	WebOrigin   string `json:"web_origin"`
	WebLogin    string `json:"web_login"`
	Library     string `json:"library"`
}

func base(env, fallback string) string {
	if v := os.Getenv(env); v != "" {
		return v
	}
	return fallback
}

func Runtime() string {
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		return filepath.Join(d, "rollcue")
	}
	return filepath.Join(os.TempDir(), "rollcue-"+strconv.Itoa(os.Getuid()))
}

func Data() string {
	return filepath.Join(base("XDG_DATA_HOME", filepath.Join(os.Getenv("HOME"), ".local/share")), "rollcue")
}

func Cache() string {
	return filepath.Join(base("XDG_CACHE_HOME", filepath.Join(os.Getenv("HOME"), ".cache")), "rollcue")
}

func Path() string {
	return filepath.Join(base("XDG_CONFIG_HOME", filepath.Join(os.Getenv("HOME"), ".config")), "rollcue/config.json")
}

func Load(path string) (Config, error) {
	c := Config{Node: "node"}
	f, err := os.Open(path)
	if err != nil {
		return c, err
	}
	defer f.Close()
	d := json.NewDecoder(f)
	d.DisallowUnknownFields()
	if err = d.Decode(&c); err != nil {
		return c, err
	}
	if d.Decode(new(any)) != io.EOF {
		return c, errors.New("trailing config data")
	}
	return c, nil
}

func Private(dir string) error {
	if !filepath.IsAbs(dir) {
		return errors.New("private directory must be absolute")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	s, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !s.IsDir() || s.Mode().Perm()&0077 != 0 || s.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
		return fmt.Errorf("need an owned private directory: %s", dir)
	}
	return nil
}
