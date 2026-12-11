package august

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"unicode"

	"github.com/google/uuid"
)

// AugustStore is one named collection of records inside an August instance.
type AugustStore struct {
	mu     sync.RWMutex
	parent *August
	name   string
	data   map[string]interface{}
}

// Set stores a value by id, creating it or replacing the previous value.
// The value is written to disk before the change is reported to the event callback.
func (as *AugustStore) Set(id string, val interface{}) error {
	if err := validateID(id); err != nil {
		return err
	}
	stored, err := as.coerce(val)
	if err != nil {
		return err
	}
	dir, format, err := as.location()
	if err != nil {
		return err
	}
	payload, err := marshalWith(format, stored)
	if err != nil {
		return err
	}

	created, err := as.writeRecord(filepath.Join(dir, id+"."+format), id, stored, payload)
	if err != nil {
		return err
	}
	eventType := "update"
	if created {
		eventType = "create"
	}
	as.fire(eventType, id)
	return nil
}

// New stores val under a generated id and returns that id.
func (as *AugustStore) New(val interface{}) (string, error) {
	id := uuid.New().String()
	if err := as.Set(id, val); err != nil {
		return "", err
	}
	return id, nil
}

// Get returns a copy of the value stored at id.
func (as *AugustStore) Get(id string) (interface{}, error) {
	if err := validateID(id); err != nil {
		return nil, err
	}
	as.mu.RLock()
	defer as.mu.RUnlock()
	val, ok := as.data[id]
	if !ok {
		return nil, fmt.Errorf("no value found for id %s in store %s", id, as.name)
	}
	return cloneStored(val), nil
}

// Delete removes a record from memory and deletes its file.
func (as *AugustStore) Delete(id string) error {
	if err := validateID(id); err != nil {
		return err
	}
	dir, format, err := as.location()
	if err != nil {
		return err
	}
	if err := as.deleteRecord(filepath.Join(dir, id+"."+format), id); err != nil {
		return err
	}
	as.fire("delete", id)
	return nil
}

// GetIds returns the ids currently in the store. The result is empty when the
// store has no records.
func (as *AugustStore) GetIds() []string {
	as.mu.RLock()
	defer as.mu.RUnlock()
	var ids []string
	for id := range as.data {
		ids = append(ids, id)
	}
	return ids
}

// GetAll returns a copy of every value in the store.
// An empty store returns an error, matching the historical behavior.
func (as *AugustStore) GetAll() (map[string]interface{}, error) {
	as.mu.RLock()
	defer as.mu.RUnlock()
	if len(as.data) == 0 {
		return nil, fmt.Errorf("no data found for store: %s", as.name)
	}
	out := make(map[string]interface{}, len(as.data))
	for id, val := range as.data {
		out[id] = cloneStored(val)
	}
	return out, nil
}

// Purge deletes every record in the store.
func (as *AugustStore) Purge() error {
	for _, id := range as.GetIds() {
		if err := as.Delete(id); err != nil {
			return err
		}
	}
	return nil
}

// ValidateId reports whether id is safe to use as a file name.
// Ids may contain letters, digits, and dashes.
func (as *AugustStore) ValidateId(id string) error {
	return validateID(id)
}

func (as *AugustStore) writeRecord(filename, id string, stored interface{}, payload []byte) (bool, error) {
	as.mu.Lock()
	defer as.mu.Unlock()

	prev, exists := as.data[id]
	as.data[id] = stored
	as.parent.noteSelfWrite(as.name, id, payload)
	if err := os.WriteFile(filename, payload, 0644); err != nil {
		if exists {
			as.data[id] = prev
		} else {
			delete(as.data, id)
		}
		return false, err
	}
	return !exists, nil
}

func (as *AugustStore) deleteRecord(filename, id string) error {
	as.mu.Lock()
	defer as.mu.Unlock()
	if _, ok := as.data[id]; !ok {
		return fmt.Errorf("no value found for id %s in store %s", id, as.name)
	}
	as.parent.noteSelfDelete(as.name, id)
	if err := os.Remove(filename); err != nil && !os.IsNotExist(err) {
		as.parent.clearSelfDelete(as.name, id)
		return err
	}
	delete(as.data, id)
	return nil
}

// removeLocal drops a record that the filesystem watcher already saw disappear.
func (as *AugustStore) removeLocal(id string) error {
	if err := validateID(id); err != nil {
		return err
	}
	as.mu.Lock()
	if _, ok := as.data[id]; !ok {
		as.mu.Unlock()
		return fmt.Errorf("no value found for id %s in store %s", id, as.name)
	}
	delete(as.data, id)
	as.mu.Unlock()
	as.fire("delete", id)
	return nil
}

func (as *AugustStore) loadFromFile(id string) error {
	if err := validateID(id); err != nil {
		return err
	}
	dir, format, err := as.location()
	if err != nil {
		return err
	}
	typ, err := as.registeredType()
	if err != nil {
		return err
	}
	filename := filepath.Join(dir, id+"."+format)
	if as.parent != nil {
		as.parent.logf("Loading file: %s", filename)
	}

	updated, created, err := as.applyFile(filename, id, format, typ)
	if err != nil || !updated {
		return err
	}
	eventType := "update"
	if created {
		eventType = "create"
	}
	as.fire(eventType, id)
	return nil
}

func (as *AugustStore) applyFile(filename, id, format string, typ reflect.Type) (bool, bool, error) {
	as.mu.Lock()
	defer as.mu.Unlock()

	file, err := os.ReadFile(filename)
	if err != nil {
		return false, false, err
	}
	// Our own Set just wrote these bytes. Memory is already up to date, and
	// reporting the watcher event would deliver a second update.
	if as.parent != nil && as.parent.isSelfWrite(as.name, id, file) {
		return false, false, nil
	}
	stored, err := decodeStored(format, file, typ)
	if err != nil {
		return false, false, err
	}
	_, exists := as.data[id]
	if as.parent != nil {
		as.parent.clearSelfDelete(as.name, id)
	}
	as.data[id] = stored
	return true, !exists, nil
}

func (as *AugustStore) fire(eventName, id string) {
	if as.parent == nil {
		return
	}
	as.parent.logf("[EVENT FIRED] %s::%s::%s", eventName, as.name, id)
	if fn := as.parent.getEventFunc(); fn != nil {
		fn(eventName, as.name, id)
	}
}

func (as *AugustStore) location() (string, string, error) {
	if as.parent == nil {
		return "", "", fmt.Errorf("store %s is not attached to august", as.name)
	}
	dir, err := as.parent.storePath(as.name)
	if err != nil {
		return "", "", err
	}
	as.parent.mu.RLock()
	format := as.parent.config.Format
	as.parent.mu.RUnlock()
	if format == "" {
		return "", "", fmt.Errorf("store format is not configured")
	}
	return dir, format, nil
}

func (as *AugustStore) registeredType() (reflect.Type, error) {
	if as.parent == nil {
		return nil, fmt.Errorf("store %s is not attached to august", as.name)
	}
	as.parent.mu.RLock()
	defer as.parent.mu.RUnlock()
	typ, ok := as.parent.storeRegistry[as.name]
	if !ok || typ == nil {
		return nil, fmt.Errorf("store %s is not registered", as.name)
	}
	return typ, nil
}

func (as *AugustStore) coerce(val interface{}) (interface{}, error) {
	rv := reflect.ValueOf(val)
	if !rv.IsValid() || (rv.Kind() == reflect.Ptr && rv.IsNil()) {
		return nil, fmt.Errorf("value cannot be nil")
	}
	typ, err := as.registeredType()
	if err != nil {
		return nil, err
	}
	switch {
	case rv.Type() == typ:
		return cloneStored(val), nil
	case typ.Kind() != reflect.Ptr && rv.Kind() == reflect.Ptr && rv.Type().Elem() == typ:
		return rv.Elem().Interface(), nil
	case typ.Kind() == reflect.Ptr && rv.Type() == typ.Elem():
		cp := reflect.New(typ.Elem())
		cp.Elem().Set(rv)
		return cp.Interface(), nil
	default:
		return nil, fmt.Errorf("invalid type %T for store %s (want %s)", val, as.name, typ)
	}
}

func cloneStored(val interface{}) interface{} {
	if val == nil {
		return nil
	}
	rv := reflect.ValueOf(val)
	if !rv.IsValid() || rv.Kind() != reflect.Ptr || rv.IsNil() {
		return val
	}
	cp := reflect.New(rv.Type().Elem())
	cp.Elem().Set(rv.Elem())
	return cp.Interface()
}

func decodeStored(format string, file []byte, typ reflect.Type) (interface{}, error) {
	base := typ
	asPointer := false
	if typ.Kind() == reflect.Ptr {
		asPointer = true
		base = typ.Elem()
	}
	target := reflect.New(base)
	if err := unmarshalWith(format, file, target.Interface()); err != nil {
		return nil, err
	}
	if !target.IsValid() || target.IsNil() {
		return nil, fmt.Errorf("stored value is null")
	}
	if asPointer {
		return target.Interface(), nil
	}
	return target.Elem().Interface(), nil
}

func validateID(id string) error {
	if id == "" {
		return fmt.Errorf("id cannot be empty")
	}
	for _, r := range id {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' {
			return fmt.Errorf("detected invalid character '%s' in id. Only alphanumeric chars and dashes are accepted", string(r))
		}
	}
	return nil
}

func idFromFilename(name, format string) (string, bool) {
	suffix := "." + format
	if format == "" || !strings.HasSuffix(name, suffix) {
		return "", false
	}
	id := strings.TrimSuffix(name, suffix)
	if err := validateID(id); err != nil {
		return "", false
	}
	return id, true
}
