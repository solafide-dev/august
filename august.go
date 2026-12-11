package august

import (
	"crypto/sha256"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	l "log"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"

	"github.com/fsnotify/fsnotify"
	"gopkg.in/yaml.v3"
)

// AugustEventFunc is called after a record is created, updated, or deleted.
// The callback runs without August locks held, so it may call back into the store.
type AugustEventFunc func(event, store, id string)

// August is a file-backed collection of named stores.
//
// a.mu guards config, the registry, the storage map, started, and eventFunc.
// Each store guards its own records with AugustStore.mu. Do not acquire a.mu
// while holding a store lock. selfMu guards selfMods only. watchMu guards
// watcher and may be held while acquiring a.mu; never acquire watchMu while
// holding a.mu.
type August struct {
	mu            sync.RWMutex
	storeRegistry map[string]reflect.Type
	config        AugustConfig
	storage       map[string]*AugustStore
	eventFunc     AugustEventFunc
	logger        *l.Logger
	started       bool

	selfMu   sync.Mutex
	selfMods map[string]selfMod

	watchMu sync.Mutex
	watcher *fsnotify.Watcher
}

// selfMod remembers a write or delete this process just performed so the
// filesystem watcher does not apply that change a second time.
type selfMod struct {
	delete  bool
	hasHash bool
	hash    [32]byte
}

type AugustConfigOption string

func (c AugustConfigOption) String() string {
	return string(c)
}

const (
	// Storage directory for August to keep files.
	Config_StorageDir AugustConfigOption = "StorageDir"
	Config_Verbose    AugustConfigOption = "Verbose"
	Config_Format     AugustConfigOption = "Format"
	Config_FSNotify   AugustConfigOption = "FSNotify"
)

// AugustConfig stores basic configuration for August.
type AugustConfig struct {
	StorageDir string // Storage directory for August to keep files.
	Verbose    bool   // Enable logging.
	Format     string
	FSNotify   bool
}

// Init creates a new August instance. Logging is off until Verbose is enabled.
func Init() *August {
	return &August{
		storeRegistry: make(map[string]reflect.Type),
		config: AugustConfig{
			StorageDir: "./storage",
			Verbose:    false,
			Format:     "json",
			FSNotify:   true,
		},
		storage:   make(map[string]*AugustStore),
		eventFunc: func(event, store, id string) {},
		logger:    l.New(io.Discard, "[August] ", l.LstdFlags|l.Lshortfile),
		selfMods:  make(map[string]selfMod),
	}
}

func (a *August) logf(format string, args ...interface{}) {
	if a == nil || a.logger == nil {
		return
	}
	a.logger.Printf(format, args...)
}

// Verbose enables logging for this instance.
func (a *August) Verbose() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.config.Verbose = true
	a.logger.SetOutput(os.Stdout)
}

// Config sets one configuration option.
// Format must be json, yaml, or xml. Unknown options and mismatched types
// return an error instead of panicking.
func (a *August) Config(k AugustConfigOption, v interface{}) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	field := reflect.ValueOf(&a.config).Elem().FieldByName(k.String())
	if !field.IsValid() || !field.CanSet() {
		return fmt.Errorf("unknown config option: %s", k)
	}
	rv := reflect.ValueOf(v)
	if !rv.IsValid() || !rv.Type().AssignableTo(field.Type()) {
		return fmt.Errorf("invalid type %T for config %s", v, k)
	}

	switch k {
	case Config_Format:
		switch v.(string) {
		case "json", "yaml", "xml":
		default:
			return fmt.Errorf("invalid format: %s", v)
		}
	case Config_StorageDir:
		dir := strings.TrimSpace(v.(string))
		if dir == "" {
			return fmt.Errorf("storage directory cannot be empty")
		}
		if _, err := filepath.Abs(dir); err != nil {
			return fmt.Errorf("storage directory: %w", err)
		}
		rv = reflect.ValueOf(dir)
	}

	field.Set(rv)
	if k == Config_Verbose {
		if v.(bool) {
			a.logger.SetOutput(os.Stdout)
		} else {
			a.logger.SetOutput(io.Discard)
		}
	}
	a.logf("Config: %+v", a.config)
	return nil
}

// SetEventFunc installs the callback invoked after creates, updates, and deletes.
// A nil function disables the callback.
func (a *August) SetEventFunc(f AugustEventFunc) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if f == nil {
		f = func(event, store, id string) {}
	}
	a.eventFunc = f
}

func (a *August) getEventFunc() AugustEventFunc {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.eventFunc
}

// Marshal encodes input in the configured format.
func (a *August) Marshal(input interface{}) ([]byte, error) {
	a.mu.RLock()
	format := a.config.Format
	a.mu.RUnlock()
	return marshalWith(format, input)
}

// Unmarshal decodes input in the configured format into output.
func (a *August) Unmarshal(input []byte, output interface{}) error {
	a.mu.RLock()
	format := a.config.Format
	a.mu.RUnlock()
	return unmarshalWith(format, input, output)
}

func marshalWith(format string, input interface{}) ([]byte, error) {
	switch format {
	case "json":
		return json.MarshalIndent(input, "", "  ")
	case "yaml":
		return yaml.Marshal(input)
	case "xml":
		return xml.MarshalIndent(input, "", "  ")
	default:
		return nil, fmt.Errorf("invalid format: %s", format)
	}
}

func unmarshalWith(format string, input []byte, output interface{}) error {
	switch format {
	case "json":
		return json.Unmarshal(input, output)
	case "yaml":
		return yaml.Unmarshal(input, output)
	case "xml":
		return xml.Unmarshal(input, output)
	default:
		return fmt.Errorf("invalid format: %s", format)
	}
}

// GetStore returns the named store. The returned pointer is the store August
// itself uses, so later calls for the same name return the same value.
func (a *August) GetStore(name string) (*AugustStore, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	store, ok := a.storage[name]
	if !ok {
		return nil, fmt.Errorf("data store %s not found", name)
	}
	return store, nil
}

// Register associates a store name with the concrete type of exemplar.
// Pass a value or a typed nil pointer, for example Person{} or (*Person)(nil).
// Register after Run creates the folder, loads any files already there, and
// watches the folder when filesystem notifications are enabled.
func (a *August) Register(name string, exemplar interface{}) error {
	if err := validateStoreName(name); err != nil {
		return err
	}
	if exemplar == nil {
		return fmt.Errorf("cannot register a nil store type")
	}
	typ := reflect.TypeOf(exemplar)
	if err := checkStoreType(typ); err != nil {
		return err
	}

	a.mu.Lock()
	if _, exists := a.storeRegistry[name]; exists {
		a.mu.Unlock()
		return fmt.Errorf("store %s is already registered", name)
	}
	a.storeRegistry[name] = typ
	a.storage[name] = &AugustStore{
		name:   name,
		parent: a,
		data:   make(map[string]interface{}),
	}
	started := a.started
	a.mu.Unlock()
	a.logf("Registering store: %s of type %s", name, typ)

	if !started {
		return nil
	}
	if err := a.activateStore(name); err != nil {
		a.dropStore(name)
		return err
	}
	return nil
}

func (a *August) dropStore(name string) {
	a.mu.Lock()
	delete(a.storeRegistry, name)
	delete(a.storage, name)
	a.mu.Unlock()
}

func checkStoreType(typ reflect.Type) error {
	if typ == nil {
		return fmt.Errorf("cannot register a nil store type")
	}
	base := typ
	if typ.Kind() == reflect.Ptr {
		base = typ.Elem()
		if base.Kind() == reflect.Ptr {
			return fmt.Errorf("store type %s is too indirect", typ)
		}
	}
	switch base.Kind() {
	case reflect.Chan, reflect.Func, reflect.UnsafePointer, reflect.Interface, reflect.Invalid:
		return fmt.Errorf("store type %s cannot be stored", typ)
	default:
		return nil
	}
}

func validateStoreName(name string) error {
	if name == "" || name == "." || name == ".." {
		return fmt.Errorf("invalid store name %q", name)
	}
	if strings.ContainsAny(name, `/\:`+"\x00") {
		return fmt.Errorf("invalid store name %q", name)
	}
	return nil
}

// populateRegistry loads the files already on disk for one store.
func (a *August) populateRegistry(name string) error {
	a.mu.RLock()
	store := a.storage[name]
	_, registered := a.storeRegistry[name]
	a.mu.RUnlock()
	if !registered || store == nil {
		return fmt.Errorf("store %s does not exist", name)
	}

	dir, err := a.storePath(name)
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}

	a.mu.RLock()
	format := a.config.Format
	a.mu.RUnlock()

	for _, entry := range entries {
		if !regularFile(entry) {
			continue
		}
		id, ok := idFromFilename(entry.Name(), format)
		if !ok {
			continue
		}
		a.logf("Loading file: %s for registry %s as ID %s", entry.Name(), name, id)
		if err := store.loadFromFile(id); err != nil {
			a.logf("Error loading file %s: %s", entry.Name(), err)
		}
	}
	return nil
}

func regularFile(entry os.DirEntry) bool {
	if entry.IsDir() {
		return false
	}
	if entry.Type().IsRegular() {
		return true
	}
	info, err := entry.Info()
	return err == nil && info.Mode().IsRegular()
}

// Run creates store folders, loads existing files, and optionally watches them.
func (a *August) Run() error {
	a.mu.Lock()
	if a.started {
		a.mu.Unlock()
		return fmt.Errorf("august is already running")
	}
	a.started = true
	names := make([]string, 0, len(a.storeRegistry))
	for name := range a.storeRegistry {
		names = append(names, name)
	}
	watch := a.config.FSNotify
	a.mu.Unlock()

	if err := a.initStorage(names); err != nil {
		a.markStopped()
		return err
	}
	for _, name := range names {
		if err := a.populateRegistry(name); err != nil {
			a.markStopped()
			return err
		}
	}
	if !watch {
		return nil
	}
	if err := a.startWatcher(); err != nil {
		a.markStopped()
		return err
	}
	return nil
}

func (a *August) markStopped() {
	a.mu.Lock()
	a.started = false
	a.mu.Unlock()
}

// Close stops the filesystem watcher and releases its directory handles.
// Records stay in memory and can still be read or written. Call Run again to
// resume watching. Close is safe to call more than once.
func (a *August) Close() error {
	a.watchMu.Lock()
	watcher := a.watcher
	a.watcher = nil
	a.watchMu.Unlock()

	var err error
	if watcher != nil {
		err = watcher.Close()
	}
	a.markStopped()
	return err
}

func (a *August) initStorage(names []string) error {
	root, err := a.storageDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(root, os.ModePerm); err != nil {
		return err
	}
	for _, name := range names {
		if err := os.MkdirAll(filepath.Join(root, name), os.ModePerm); err != nil {
			return err
		}
	}
	return nil
}

func (a *August) activateStore(name string) error {
	dir, err := a.storePath(name)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, os.ModePerm); err != nil {
		return err
	}
	if err := a.populateRegistry(name); err != nil {
		return err
	}

	a.watchMu.Lock()
	defer a.watchMu.Unlock()
	if a.watcher == nil {
		return nil
	}
	return a.watcher.Add(dir)
}

func (a *August) startWatcher() error {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}

	a.watchMu.Lock()
	a.watcher = watcher
	dirs, err := a.storeDirs()
	if err != nil {
		a.watcher = nil
		a.watchMu.Unlock()
		watcher.Close()
		return err
	}
	for _, dir := range dirs {
		if err := watcher.Add(dir); err != nil {
			a.watcher = nil
			a.watchMu.Unlock()
			watcher.Close()
			return fmt.Errorf("watch %s: %w", dir, err)
		}
	}
	a.watchMu.Unlock()

	go a.serveWatcher(watcher)
	a.logf("Starting FSNotify watcher...")
	return nil
}

func (a *August) serveWatcher(watcher *fsnotify.Watcher) {
	for {
		select {
		case event, ok := <-watcher.Events:
			if !ok {
				return
			}
			a.handleFSEvent(event)
		case err, ok := <-watcher.Errors:
			if !ok {
				return
			}
			a.logf("fsnotify error: %s", err)
		}
	}
}

func (a *August) handleFSEvent(event fsnotify.Event) {
	writeLike := event.Has(fsnotify.Create) || event.Has(fsnotify.Write)
	removeLike := event.Has(fsnotify.Remove) || event.Has(fsnotify.Rename)
	if !writeLike && !removeLike {
		a.logf("ignored file change event: %s", event)
		return
	}

	storeName, id, ok := a.parseEventPath(event.Name)
	if !ok {
		a.logf("[FS Notify] invalid file change event: %s", event)
		return
	}

	// A rename or remove drops the record. Combined with a write, keep the
	// record when the file is still there (editors often emit both).
	if removeLike && !writeLike {
		a.handleFSRemove(storeName, id, event.Name)
		return
	}
	if _, err := os.Stat(event.Name); err != nil {
		if os.IsNotExist(err) {
			a.handleFSRemove(storeName, id, event.Name)
			return
		}
		a.logf("fsnotify stat %s: %s", event.Name, err)
		return
	}

	store, err := a.GetStore(storeName)
	if err != nil {
		a.logf("[FS Notify] error getting store: %s", err)
		return
	}
	a.logf("[FS Notify] File Modified: %s", event.Name)
	if err := store.loadFromFile(id); err != nil {
		a.logf("error loading file: %s", err)
	}
}

func (a *August) handleFSRemove(storeName, id, path string) {
	if a.consumeSelfDelete(storeName, id) {
		a.logf("[FS Notify] skipping self-triggered delete %s/%s", storeName, id)
		return
	}
	store, err := a.GetStore(storeName)
	if err != nil {
		a.logf("[FS Notify] error getting store: %s", err)
		return
	}
	a.logf("[FS Notify] File Deleted: %s", path)
	if err := store.removeLocal(id); err != nil {
		a.logf("error deleting record: %s", err)
	}
}

func (a *August) parseEventPath(path string) (string, string, bool) {
	root, err := a.storageDir()
	if err != nil {
		return "", "", false
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return "", "", false
	}
	rel, err := filepath.Rel(root, absPath)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", "", false
	}

	dir, file := filepath.Split(rel)
	dir = strings.TrimSuffix(dir, string(filepath.Separator))
	if dir == "" || file == "" || strings.ContainsRune(dir, filepath.Separator) {
		return "", "", false
	}
	if err := validateStoreName(dir); err != nil {
		return "", "", false
	}

	a.mu.RLock()
	format := a.config.Format
	a.mu.RUnlock()
	id, ok := idFromFilename(file, format)
	if !ok {
		return "", "", false
	}
	return dir, id, true
}

func (a *August) storageDir() (string, error) {
	a.mu.RLock()
	dir := a.config.StorageDir
	a.mu.RUnlock()
	if strings.TrimSpace(dir) == "" {
		return "", fmt.Errorf("storage directory cannot be empty")
	}
	return filepath.Abs(dir)
}

func (a *August) storePath(name string) (string, error) {
	root, err := a.storageDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, name), nil
}

func (a *August) storeDirs() ([]string, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	root, err := filepath.Abs(a.config.StorageDir)
	if err != nil {
		return nil, err
	}
	dirs := make([]string, 0, len(a.storage))
	for name := range a.storage {
		dirs = append(dirs, filepath.Join(root, name))
	}
	return dirs, nil
}

func modKey(store, id string) string {
	return store + "\x00" + id
}

func (a *August) noteSelfWrite(store, id string, data []byte) {
	sum := sha256.Sum256(data)
	a.selfMu.Lock()
	a.selfMods[modKey(store, id)] = selfMod{hasHash: true, hash: sum}
	a.selfMu.Unlock()
}

func (a *August) isSelfWrite(store, id string, data []byte) bool {
	sum := sha256.Sum256(data)
	a.selfMu.Lock()
	defer a.selfMu.Unlock()
	mark, ok := a.selfMods[modKey(store, id)]
	return ok && mark.hasHash && !mark.delete && mark.hash == sum
}

func (a *August) noteSelfDelete(store, id string) {
	a.selfMu.Lock()
	a.selfMods[modKey(store, id)] = selfMod{delete: true}
	a.selfMu.Unlock()
}

func (a *August) consumeSelfDelete(store, id string) bool {
	key := modKey(store, id)
	a.selfMu.Lock()
	defer a.selfMu.Unlock()
	mark, ok := a.selfMods[key]
	if !ok || !mark.delete {
		return false
	}
	delete(a.selfMods, key)
	return true
}

func (a *August) clearSelfDelete(store, id string) {
	key := modKey(store, id)
	a.selfMu.Lock()
	defer a.selfMu.Unlock()
	mark, ok := a.selfMods[key]
	if ok && mark.delete {
		delete(a.selfMods, key)
	}
}
