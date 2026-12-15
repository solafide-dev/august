package august

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type Person struct {
	Name string `json:"name" yaml:"name" xml:"name"`
	Age  int    `json:"age" yaml:"age" xml:"age"`
}

type Car struct {
	Make  string `json:"make" yaml:"make" xml:"make"`
	Model string `json:"model" yaml:"model" xml:"model"`
}

func newTestAugust(t *testing.T, format string, watch bool) (*August, string) {
	t.Helper()
	dir := t.TempDir()
	a := Init()
	t.Cleanup(func() { _ = a.Close() })
	if err := a.Config(Config_StorageDir, dir); err != nil {
		t.Fatal(err)
	}
	if format != "" {
		if err := a.Config(Config_Format, format); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.Config(Config_FSNotify, watch); err != nil {
		t.Fatal(err)
	}
	return a, dir
}

func registerPeople(t *testing.T, a *August) *AugustStore {
	t.Helper()
	if err := a.Register("people", Person{}); err != nil {
		t.Fatal(err)
	}
	if err := a.Run(); err != nil {
		t.Fatal(err)
	}
	store, err := a.GetStore("people")
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func TestRoundTripAndCopies(t *testing.T) {
	a, dir := newTestAugust(t, "json", false)
	store := registerPeople(t, a)

	if _, err := store.GetAll(); err == nil {
		t.Fatal("empty GetAll should return an error")
	}
	if ids := store.GetIds(); len(ids) != 0 {
		t.Fatalf("ids = %#v", ids)
	}

	if err := store.Set("jane-doe", &Person{Name: "Jane", Age: 28}); err != nil {
		t.Fatal(err)
	}
	got, err := store.Get("jane-doe")
	if err != nil {
		t.Fatal(err)
	}
	person, ok := got.(Person)
	if !ok {
		t.Fatalf("got type %T", got)
	}
	if person.Name != "Jane" || person.Age != 28 {
		t.Fatalf("person = %+v", person)
	}
	person.Age = 99
	again, err := store.Get("jane-doe")
	if err != nil {
		t.Fatal(err)
	}
	if again.(Person).Age != 28 {
		t.Fatalf("store changed with the returned copy: %+v", again)
	}

	all, err := store.GetAll()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := all["jane-doe"].(Person); !ok {
		t.Fatalf("GetAll type = %T", all["jane-doe"])
	}

	raw, err := os.ReadFile(filepath.Join(dir, "people", "jane-doe.json"))
	if err != nil {
		t.Fatal(err)
	}
	var disk Person
	if err := json.Unmarshal(raw, &disk); err != nil {
		t.Fatal(err)
	}
	if disk != (Person{Name: "Jane", Age: 28}) {
		t.Fatalf("disk = %+v", disk)
	}

	id, err := store.New(Person{Name: "John", Age: 30})
	if err != nil {
		t.Fatal(err)
	}
	if id == "" {
		t.Fatal("empty id")
	}
	if _, err := store.Get(id); err != nil {
		t.Fatal(err)
	}

	reloaded := Init()
	t.Cleanup(func() { _ = reloaded.Close() })
	if err := reloaded.Config(Config_StorageDir, dir); err != nil {
		t.Fatal(err)
	}
	if err := reloaded.Config(Config_FSNotify, false); err != nil {
		t.Fatal(err)
	}
	if err := reloaded.Register("people", Person{}); err != nil {
		t.Fatal(err)
	}
	if err := reloaded.Run(); err != nil {
		t.Fatal(err)
	}
	other, err := reloaded.GetStore("people")
	if err != nil {
		t.Fatal(err)
	}
	persisted, err := other.Get("jane-doe")
	if err != nil {
		t.Fatal(err)
	}
	if persisted.(Person).Name != "Jane" {
		t.Fatalf("reloaded = %+v", persisted)
	}
}

func TestGetStoreIsStable(t *testing.T) {
	a, _ := newTestAugust(t, "json", false)
	store := registerPeople(t, a)
	again, err := a.GetStore("people")
	if err != nil {
		t.Fatal(err)
	}
	if store != again {
		t.Fatal("GetStore returned a copy of the store")
	}
	missing, err := a.GetStore("missing")
	if err == nil || missing != nil {
		t.Fatalf("missing store = %v, %v", missing, err)
	}
}

func TestRejectsBadInput(t *testing.T) {
	a, _ := newTestAugust(t, "json", false)
	store := registerPeople(t, a)

	var nilPerson *Person
	cases := []struct {
		id  string
		val interface{}
	}{
		{id: "", val: Person{Name: "Jane"}},
		{id: "has space", val: Person{Name: "Jane"}},
		{id: "../jane", val: Person{Name: "Jane"}},
		{id: "jane-doe", val: nil},
		{id: "jane-doe", val: nilPerson},
		{id: "jane-doe", val: "not a person"},
	}
	for _, tc := range cases {
		if err := store.Set(tc.id, tc.val); err == nil {
			t.Fatalf("Set(%q, %T) succeeded", tc.id, tc.val)
		}
	}
	if _, err := store.Get("jane-doe"); err == nil {
		t.Fatal("invalid sets stored a value")
	}

	id, err := store.New(Car{Make: "Ford"})
	if err == nil || id != "" {
		t.Fatalf("New returned id %q err %v", id, err)
	}

	if err := a.Register(`..\people`, Person{}); err == nil {
		t.Fatal("path store name accepted")
	}
	if err := a.Register(".", Person{}); err == nil {
		t.Fatal("dot store name accepted")
	}
	if err := a.Register("people", Person{}); err == nil {
		t.Fatal("duplicate register succeeded")
	}
	if err := a.Register("chans", make(chan int)); err == nil {
		t.Fatal("channel type accepted")
	}
	if err := a.Run(); err == nil {
		t.Fatal("second Run succeeded")
	}
}

func TestConfigValidation(t *testing.T) {
	a := Init()
	t.Cleanup(func() { _ = a.Close() })
	if err := a.Config(Config_Format, 12); err == nil {
		t.Fatal("expected type error")
	}
	if err := a.Config(AugustConfigOption("Nope"), true); err == nil {
		t.Fatal("expected unknown option error")
	}
	if err := a.Config(Config_Format, "toml"); err == nil {
		t.Fatal("expected format error")
	}
	if err := a.Config(Config_StorageDir, " "); err == nil {
		t.Fatal("expected empty directory error")
	}
	if err := a.Config(Config_Verbose, true); err != nil {
		t.Fatal(err)
	}
	if err := a.Config(Config_Verbose, false); err != nil {
		t.Fatal(err)
	}
	if a.config.Format != "json" {
		t.Fatalf("format changed to %s", a.config.Format)
	}
	body, err := a.Marshal(map[string]string{"a": "b"})
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(body) {
		t.Fatalf("marshal = %s", body)
	}

	other := Init()
	t.Cleanup(func() { _ = other.Close() })
	a.Verbose()
	if !a.config.Verbose || other.config.Verbose {
		t.Fatalf("verbose leaked: a=%v b=%v", a.config.Verbose, other.config.Verbose)
	}
}

func TestLoadSkipsUnsafeFilesAndKeepsGoodData(t *testing.T) {
	a, dir := newTestAugust(t, "json", false)
	people := filepath.Join(dir, "people")
	if err := os.MkdirAll(people, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(people, "a"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(people, "notesjson"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(people, "{"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(people, "skip.json"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(people, "bad.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(people, "jane-doe.json"), []byte("{\"name\":\"Jane\",\"age\":28}"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := a.Register("people", Person{}); err != nil {
		t.Fatal(err)
	}
	if err := a.Run(); err != nil {
		t.Fatal(err)
	}
	store, err := a.GetStore("people")
	if err != nil {
		t.Fatal(err)
	}
	ids := store.GetIds()
	if len(ids) != 1 || ids[0] != "jane-doe" {
		t.Fatalf("ids = %#v", ids)
	}

	if err := os.WriteFile(filepath.Join(people, "jane-doe.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := store.syncRecord("jane-doe"); err == nil {
		t.Fatal("corrupt file should fail to load")
	}
	got, err := store.Get("jane-doe")
	if err != nil {
		t.Fatal(err)
	}
	if got.(Person).Age != 28 {
		t.Fatalf("corrupt load wiped data: %+v", got)
	}
}

func TestFailedWriteRollsBack(t *testing.T) {
	a, dir := newTestAugust(t, "json", false)
	store := registerPeople(t, a)
	people := filepath.Join(dir, "people")
	if err := os.RemoveAll(people); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(people, []byte("not a directory"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := store.Set("jane-doe", Person{Name: "Jane", Age: 28}); err == nil {
		t.Fatal("expected write to fail")
	}
	if _, err := store.Get("jane-doe"); err == nil {
		t.Fatal("failed write left the value in memory")
	}
}

func TestNilStoredValueDoesNotPanic(t *testing.T) {
	a, _ := newTestAugust(t, "json", false)
	store := registerPeople(t, a)
	store.mu.Lock()
	store.data["jane-doe"] = nil
	store.mu.Unlock()
	got, err := store.Get("jane-doe")
	if err != nil {
		t.Fatal(err)
	}
	if got != nil {
		t.Fatalf("got %#v", got)
	}
}

func TestPurgeAndPointerRegistration(t *testing.T) {
	a, _ := newTestAugust(t, "json", false)
	if err := a.Register("people", (*Person)(nil)); err != nil {
		t.Fatal(err)
	}
	if err := a.Run(); err != nil {
		t.Fatal(err)
	}
	store, err := a.GetStore("people")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Set("jane-doe", Person{Name: "Jane", Age: 28}); err != nil {
		t.Fatal(err)
	}
	got, err := store.Get("jane-doe")
	if err != nil {
		t.Fatal(err)
	}
	person, ok := got.(*Person)
	if !ok || person.Name != "Jane" {
		t.Fatalf("got %#v", got)
	}
	if err := store.Set("john-doe", &Person{Name: "John", Age: 30}); err != nil {
		t.Fatal(err)
	}
	if err := store.Purge(); err != nil {
		t.Fatal(err)
	}
	if ids := store.GetIds(); len(ids) != 0 {
		t.Fatalf("ids after purge = %#v", ids)
	}
	if _, err := store.Get("jane-doe"); err == nil {
		t.Fatal("purged record still present")
	}
}

func TestYAMLRoundTrip(t *testing.T) {
	a, dir := newTestAugust(t, "yaml", false)
	store := registerPeople(t, a)
	if err := store.Set("jane-doe", Person{Name: "Jane", Age: 28}); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(filepath.Join(dir, "people", "jane-doe.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(body) == 0 {
		t.Fatal("empty yaml file")
	}
	got, err := store.Get("jane-doe")
	if err != nil {
		t.Fatal(err)
	}
	if got.(Person) != (Person{Name: "Jane", Age: 28}) {
		t.Fatalf("got %+v", got)
	}
}

func TestXMLRoundTrip(t *testing.T) {
	a, _ := newTestAugust(t, "xml", false)
	store := registerPeople(t, a)
	if err := store.Set("jane-doe", Person{Name: "Jane", Age: 28}); err != nil {
		t.Fatal(err)
	}
	got, err := store.Get("jane-doe")
	if err != nil {
		t.Fatal(err)
	}
	if got.(Person) != (Person{Name: "Jane", Age: 28}) {
		t.Fatalf("got %+v", got)
	}
}

func TestEventCallbackCanReenter(t *testing.T) {
	a, _ := newTestAugust(t, "json", false)
	var seen []string
	a.SetEventFunc(func(event, storeName, id string) {
		seen = append(seen, event+":"+id)
		store, err := a.GetStore(storeName)
		if err != nil {
			t.Errorf("get store: %v", err)
			return
		}
		_ = store.GetIds()
		if event == "delete" {
			return
		}
		if _, err := store.Get(id); err != nil {
			t.Errorf("get %s: %v", id, err)
		}
		if _, err := store.GetAll(); err != nil {
			t.Errorf("get all: %v", err)
		}
	})
	store := registerPeople(t, a)
	if err := store.Set("jane-doe", Person{Name: "Jane", Age: 28}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.New(Person{Name: "John", Age: 30}); err != nil {
		t.Fatal(err)
	}
	if err := store.Delete("jane-doe"); err != nil {
		t.Fatal(err)
	}
	if len(seen) < 3 {
		t.Fatalf("events = %#v", seen)
	}
}

func TestStartupLoadCanReenter(t *testing.T) {
	a, dir := newTestAugust(t, "json", false)
	people := filepath.Join(dir, "people")
	if err := os.MkdirAll(people, 0o755); err != nil {
		t.Fatal(err)
	}
	body := []byte("{\"name\":\"Jane\",\"age\":28}")
	if err := os.WriteFile(filepath.Join(people, "jane-doe.json"), body, 0o644); err != nil {
		t.Fatal(err)
	}
	a.SetEventFunc(func(event, storeName, id string) {
		store, err := a.GetStore(storeName)
		if err != nil {
			t.Errorf("get store: %v", err)
			return
		}
		if _, err := store.Get(id); err != nil {
			t.Errorf("get during %s: %v", event, err)
		}
	})
	if err := a.Register("people", Person{}); err != nil {
		t.Fatal(err)
	}
	if err := a.Run(); err != nil {
		t.Fatal(err)
	}
}

func TestRegisterAfterRun(t *testing.T) {
	a, dir := newTestAugust(t, "json", false)
	if err := a.Register("people", Person{}); err != nil {
		t.Fatal(err)
	}
	if err := a.Run(); err != nil {
		t.Fatal(err)
	}
	if err := a.Register("cars", Car{}); err != nil {
		t.Fatal(err)
	}
	cars, err := a.GetStore("cars")
	if err != nil {
		t.Fatal(err)
	}
	if err := cars.Set("focus", Car{Make: "Ford", Model: "Focus"}); err != nil {
		t.Fatal(err)
	}

	reloaded := Init()
	t.Cleanup(func() { _ = reloaded.Close() })
	if err := reloaded.Config(Config_StorageDir, dir); err != nil {
		t.Fatal(err)
	}
	if err := reloaded.Config(Config_FSNotify, false); err != nil {
		t.Fatal(err)
	}
	if err := reloaded.Register("cars", Car{}); err != nil {
		t.Fatal(err)
	}
	if err := reloaded.Run(); err != nil {
		t.Fatal(err)
	}
	store, err := reloaded.GetStore("cars")
	if err != nil {
		t.Fatal(err)
	}
	got, err := store.Get("focus")
	if err != nil {
		t.Fatal(err)
	}
	if got.(Car).Model != "Focus" {
		t.Fatalf("got %+v", got)
	}
}

func TestConcurrentAccess(t *testing.T) {
	a, _ := newTestAugust(t, "json", false)
	store := registerPeople(t, a)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id := fmt.Sprintf("id-%d", i)
			for n := 0; n < 20; n++ {
				if err := store.Set(id, Person{Name: id, Age: n}); err != nil {
					t.Errorf("set: %v", err)
					return
				}
				if _, err := store.Get(id); err != nil {
					t.Errorf("get: %v", err)
					return
				}
				_, _ = store.GetAll()
				_ = store.GetIds()
			}
			_ = store.Delete(id)
		}(i)
	}
	wg.Wait()
}

func TestSyncFollowsTheFile(t *testing.T) {
	a, dir := newTestAugust(t, "json", false)
	var events []string
	a.SetEventFunc(func(event, _, id string) { events = append(events, event+":"+id) })
	store := registerPeople(t, a)
	path := filepath.Join(dir, "people", "jane-doe.json")
	age := func() int {
		t.Helper()
		got, err := store.Get("jane-doe")
		if err != nil {
			t.Fatal(err)
		}
		return got.(Person).Age
	}

	if err := store.Set("jane-doe", Person{Name: "Jane", Age: 28}); err != nil {
		t.Fatal(err)
	}
	own, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// An event for our own write changes nothing.
	if err := store.syncRecord("jane-doe"); err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("own write reported again: %#v", events)
	}

	// An outside edit loads, and a duplicate event for it is quiet.
	if err := os.WriteFile(path, []byte(`{"name":"Jane","age":41}`), 0o644); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := store.syncRecord("jane-doe"); err != nil {
			t.Fatal(err)
		}
	}
	if age() != 41 || len(events) != 2 {
		t.Fatalf("age %d events %#v", age(), events)
	}

	// Putting back the bytes we wrote earlier is still an outside edit.
	if err := os.WriteFile(path, own, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := store.syncRecord("jane-doe"); err != nil {
		t.Fatal(err)
	}
	if age() != 28 {
		t.Fatalf("revert to earlier bytes was skipped, age %d", age())
	}

	// A late remove event must not drop a record that was written again.
	if err := store.Delete("jane-doe"); err != nil {
		t.Fatal(err)
	}
	if err := store.Set("jane-doe", Person{Name: "Jane", Age: 30}); err != nil {
		t.Fatal(err)
	}
	if err := store.syncRecord("jane-doe"); err != nil {
		t.Fatal(err)
	}
	if age() != 30 {
		t.Fatalf("age %d", age())
	}

	// A file removed outside drops the record.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := store.syncRecord("jane-doe"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get("jane-doe"); err == nil {
		t.Fatal("record survived its file")
	}
	if last := events[len(events)-1]; last != "delete:jane-doe" {
		t.Fatalf("events %#v", events)
	}
	if len(store.synced) != 0 {
		t.Fatalf("bookkeeping left behind: %d entries", len(store.synced))
	}
}

func TestEmptyFileKeepsRecord(t *testing.T) {
	a, dir := newTestAugust(t, "yaml", false)
	store := registerPeople(t, a)
	if err := store.Set("jane-doe", Person{Name: "Jane", Age: 28}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "people", "jane-doe.yaml"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := store.syncRecord("jane-doe"); err == nil {
		t.Fatal("empty file should fail to load")
	}
	got, err := store.Get("jane-doe")
	if err != nil || got.(Person).Age != 28 {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestConfigLockedWhileRunning(t *testing.T) {
	a, dir := newTestAugust(t, "json", false)
	store := registerPeople(t, a)
	if err := store.Set("jane-doe", Person{Name: "Jane", Age: 28}); err != nil {
		t.Fatal(err)
	}
	if err := a.Config(Config_Format, "yaml"); err == nil {
		t.Fatal("format changed while running")
	}
	if err := a.Config(Config_StorageDir, t.TempDir()); err == nil {
		t.Fatal("storage directory changed while running")
	}
	if err := a.Config(Config_Verbose, false); err != nil {
		t.Fatal(err)
	}

	// Run after Close drops records whose files went away in between.
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "people", "jane-doe.json")); err != nil {
		t.Fatal(err)
	}
	if err := a.Run(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get("jane-doe"); err == nil {
		t.Fatal("record survived a restart without its file")
	}
}

func TestParseEventPath(t *testing.T) {
	root := t.TempDir()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}

	a := Init()
	t.Cleanup(func() { _ = a.Close() })
	if err := a.Config(Config_StorageDir, "./storage"); err != nil {
		t.Fatal(err)
	}

	absFile := filepath.Join(root, "storage", "people", "jane-doe.json")
	store, id, ok := a.parseEventPath(absFile)
	if !ok || store != "people" || id != "jane-doe" {
		t.Fatalf("absolute path parsed as %q %q ok=%v", store, id, ok)
	}
	store, id, ok = a.parseEventPath(filepath.Join("storage", "people", "jane-doe.json"))
	if !ok || store != "people" || id != "jane-doe" {
		t.Fatalf("relative path parsed as %q %q ok=%v", store, id, ok)
	}
	if _, _, ok := a.parseEventPath(filepath.Join(root, "storage", "people", "a")); ok {
		t.Fatal("short file was accepted")
	}
	if _, _, ok := a.parseEventPath(filepath.Join(root, "other", "people", "jane-doe.json")); ok {
		t.Fatal("path outside the storage directory was accepted")
	}
}

func TestFSNotifyRelativeStorage(t *testing.T) {
	root := t.TempDir()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}

	a := Init()
	t.Cleanup(func() { _ = a.Close() })
	if err := a.Config(Config_StorageDir, "./storage"); err != nil {
		t.Fatal(err)
	}
	if err := a.Config(Config_FSNotify, true); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var events []string
	a.SetEventFunc(func(event, storeName, id string) {
		mu.Lock()
		events = append(events, event+":"+storeName+":"+id)
		mu.Unlock()
	})
	if err := a.Register("people", Person{}); err != nil {
		t.Fatal(err)
	}
	if err := a.Run(); err != nil {
		t.Fatal(err)
	}
	waitWatcher(t, a)

	store, err := a.GetStore("people")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Set("jane-doe", Person{Name: "Jane", Age: 28}); err != nil {
		t.Fatal(err)
	}

	// Our own write used to be observed again because the skip key never matched.
	time.Sleep(800 * time.Millisecond)
	mu.Lock()
	gotEvents := append([]string(nil), events...)
	mu.Unlock()
	if len(gotEvents) != 1 || gotEvents[0] != "create:people:jane-doe" {
		t.Fatalf("events after set = %#v", gotEvents)
	}
	got, err := store.Get("jane-doe")
	if err != nil {
		t.Fatal(err)
	}
	if got.(Person).Age != 28 {
		t.Fatalf("value changed after our own write: %+v", got)
	}

	path := filepath.Join(root, "storage", "people", "jane-doe.json")
	updated := []byte("{\n  \"name\": \"Jane\",\n  \"age\": 41\n}")
	if err := os.WriteFile(path, updated, 0o644); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 5*time.Second, func() bool {
		current, err := store.Get("jane-doe")
		return err == nil && current.(Person).Age == 41
	})

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 5*time.Second, func() bool {
		_, err := store.Get("jane-doe")
		return err != nil
	})
}

func waitWatcher(t *testing.T, a *August) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		a.watchMu.Lock()
		ready := a.watcher != nil
		a.watchMu.Unlock()
		if ready {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("filesystem watcher did not start")
}

func waitFor(t *testing.T, timeout time.Duration, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("condition not met within %s", timeout)
}
