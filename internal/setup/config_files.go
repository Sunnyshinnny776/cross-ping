package setup

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// configFile keeps the original bytes until preflight checks have succeeded.
type configFile struct {
	path          string
	before, after []byte
	mode          fs.FileMode
	exists        bool
	remove        bool // save deletes the file, and its directory once empty
}

func loadConfig(path string) (*configFile, error) {
	f := &configFile{path: path, mode: 0600}
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s must be a regular configuration file", path)
	}
	f.exists = true
	f.mode = info.Mode().Perm()
	f.before, err = os.ReadFile(path)
	f.after = f.before
	return f, err
}

func (f *configFile) edit(edit func(*orderedObject) error) error {
	src := f.after
	if !f.exists && src == nil {
		src = []byte("{}")
	}
	next, err := editJSONObject(src, edit)
	if err != nil {
		return fmt.Errorf("%s: %w", f.path, err)
	}
	if !bytes.Equal(src, next) {
		f.after = next
	}
	return nil
}

func (f *configFile) save() error {
	dir := filepath.Dir(f.path)
	if f.remove {
		if !f.exists {
			return nil
		}
		current, err := loadConfig(f.path)
		if err != nil {
			return err
		}
		if !current.exists || !bytes.Equal(current.before, f.before) {
			return fmt.Errorf("%s changed; retry setup", f.path)
		}
		if err = os.Remove(f.path); err != nil {
			return err
		}
		os.Remove(dir) // only succeeds when nothing else is left in it
		return nil
	}
	if bytes.Equal(f.before, f.after) {
		return nil
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".cross-ping-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err = tmp.Chmod(f.mode); err == nil {
		_, err = tmp.Write(f.after)
	}
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	// A provider may have saved unrelated changes during setup.
	current, err := loadConfig(f.path)
	if err != nil {
		return err
	}
	if current.exists != f.exists || !bytes.Equal(current.before, f.before) {
		return fmt.Errorf("%s changed; retry setup", f.path)
	}
	return publishConfig(tmp.Name(), f.path, f.exists)
}

func editChild(o *orderedObject, key string, edit func(*orderedObject) error) error {
	old := o.get(key)
	src := old
	if src == nil {
		src = jsontext.Value("{}")
	}
	next, err := editJSONObject(src, edit)
	if err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	if bytes.Equal(next, src) {
		return nil
	}
	if bytes.Equal(bytes.TrimSpace(next), []byte("{}")) {
		next = nil
	}
	o.set(key, next)
	return nil
}

func readArray(value jsontext.Value) ([]json.RawMessage, error) {
	if value == nil {
		return nil, nil
	}
	if value.Kind() != '[' {
		return nil, errors.New("expected an array")
	}
	var items []json.RawMessage
	err := json.Unmarshal(value, &items)
	return items, err
}

func raw(v any) jsontext.Value {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	} // only JSON-native values constructed in this package
	return b
}

func sameJSON(a, b []byte) bool {
	if bytes.Equal(a, b) {
		return true
	}
	x, y := jsontext.Value(a).Clone(), jsontext.Value(b).Clone()
	return x.Canonicalize() == nil && y.Canonicalize() == nil && bytes.Equal(x, y)
}

func setArray(o *orderedObject, key string, items []json.RawMessage) {
	if len(items) == 0 {
		o.set(key, nil)
		return
	}
	value := raw(items)
	if !sameJSON(o.get(key), value) {
		o.set(key, value)
	}
}
