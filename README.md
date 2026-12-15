# August

August is a persistent data storage library for Go built on folders and flat files (`JSON`, `YAML`, or `XML`).

Each record is one human-readable file. August keeps every record in memory for fast reads, writes each change to disk, and can watch the files so that edits made outside your program show up in the store.

It is meant for data sets that are not massive, where readability and portability matter more than query power: settings, small catalogs, content you want to edit by hand or keep in version control.

## Contents

- [Install](#install)
- [Quick start](#quick-start)
- [How it works](#how-it-works)
- [Configuration](#configuration)
- [Stores and types](#stores-and-types)
- [Working with records](#working-with-records)
- [Events](#events)
- [Editing files on disk](#editing-files-on-disk)
- [Shutting down](#shutting-down)
- [Concurrency](#concurrency)
- [Limits](#limits)
- [API summary](#api-summary)
- [Development](#development)
- [Why the name August?](#why-the-name-august)
- [License](#license)

## Install

```bash
go get github.com/solafide-dev/august
```

August needs Go 1.20 or newer.

## Quick start

```go
package main

import (
	"fmt"
	"log"

	"github.com/solafide-dev/august"
)

type Person struct {
	Name string `json:"name"`
	Age  int    `json:"age"`
}

type Car struct {
	Make  string `json:"make"`
	Model string `json:"model"`
}

func main() {
	aug := august.Init()
	defer aug.Close()

	// Optional. These are the defaults.
	if err := aug.Config(august.Config_Format, "json"); err != nil {
		log.Fatal(err)
	}
	if err := aug.Config(august.Config_StorageDir, "./storage"); err != nil {
		log.Fatal(err)
	}

	// Optional. Called after every create, update, and delete.
	aug.SetEventFunc(func(event, store, id string) {
		log.Printf("Event: %s, Store: %s, ID: %s", event, store, id)
	})

	// Tie each store name to the type it holds.
	if err := aug.Register("people", Person{}); err != nil {
		log.Fatal(err)
	}
	if err := aug.Register("cars", Car{}); err != nil {
		log.Fatal(err)
	}

	// Create the folders, load existing files, and start watching them.
	if err := aug.Run(); err != nil {
		log.Fatal(err)
	}

	people, err := aug.GetStore("people")
	if err != nil {
		log.Fatal(err)
	}

	// Create or replace a record under an id you choose.
	if err := people.Set("john-doe", Person{Name: "John Doe", Age: 30}); err != nil {
		log.Fatal(err)
	}

	// Or let August generate a UUID.
	janeID, err := people.New(Person{Name: "Jane Doe", Age: 28})
	if err != nil {
		log.Fatal(err)
	}

	// Get returns interface{}, so assert the registered type.
	got, err := people.Get("john-doe")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(got.(Person).Name) // John Doe

	// Walk every record.
	for _, id := range people.GetIds() {
		p, err := people.Get(id)
		if err != nil {
			continue // deleted since GetIds
		}
		fmt.Println(id, p.(Person).Name)
	}

	if err := people.Delete(janeID); err != nil {
		log.Fatal(err)
	}
}
```

After this runs, the storage directory looks like this:

```
storage
├── people
│   └── john-doe.json
└── cars
```

`cars` is empty because nothing was stored in it. `storage/people/john-doe.json` contains:

```json
{
  "name": "John Doe",
  "age": 30
}
```

## How it works

- Every registered store is a folder inside the storage directory.
- Every record is a file in that folder named `<id>.<format>`, for example `john-doe.json`.
- `Run` loads all matching files into memory. Reads never touch the disk.
- `Set`, `New`, and `Delete` change the file first and memory second, so a record is in memory only if its write succeeded.
- With `Config_FSNotify` on, August watches the store folders. A file that is added, edited, or removed by something else is loaded, reloaded, or dropped.

Files in a store folder that do not look like records are ignored: subfolders, files with a different extension, and files whose name is not a valid id.

## Configuration

Set options with `Config` after `Init` and before `Run`. `Config` returns an error for an unknown option, a value of the wrong type, or an unsupported value.

| Option | Type | Default | Description |
| --- | --- | --- | --- |
| `Config_Format` | `string` | `"json"` | File format: `"json"`, `"yaml"`, or `"xml"`. Also the file extension, so YAML files are `.yaml`, not `.yml`. |
| `Config_StorageDir` | `string` | `"./storage"` | Directory that holds the store folders. Created by `Run` if missing. A relative path is resolved against the working directory. |
| `Config_FSNotify` | `bool` | `true` | Watch the store folders and apply outside changes. |
| `Config_Verbose` | `bool` | `false` | Log to standard output. `aug.Verbose()` is a shorthand for turning this on. |

`Config_Format`, `Config_StorageDir`, and `Config_FSNotify` cannot change while August is running. Changing them returns an error until you call `Close`. `Config_Verbose` can change at any time.

August reads only files in the configured format. If you switch formats, existing files in the old format stay on disk and are not loaded or converted.

## Stores and types

```go
err := aug.Register("people", Person{})
```

`Register` ties a store name to one Go type. The second argument is only an example of the type; its contents are not stored.

- Store names become folder names. A name cannot be empty, `.` or `..`, and cannot contain `/`, `\`, or `:`.
- Registering the same name twice returns an error.
- Channels, functions, and interface types cannot be registered.
- Register stores before `Run`. A store registered while August is running is set up right away: its folder is created, its files are loaded, and it is watched.

### Value or pointer

What you register decides what `Get` returns:

| Registered as | `Get` returns | `Set` accepts |
| --- | --- | --- |
| `Person{}` | `Person` | `Person` or `*Person` |
| `(*Person)(nil)` or `&Person{}` | `*Person` | `Person` or `*Person` |

Any other type passed to `Set` or `New` returns an error, as does a `nil` value.

### Field tags

August uses `encoding/json`, `gopkg.in/yaml.v3`, and `encoding/xml`. Add the tags for the format you use:

```go
type Person struct {
	Name string `json:"name" yaml:"name" xml:"name"`
	Age  int    `json:"age" yaml:"age" xml:"age"`
}
```

Only exported fields are stored. XML needs a struct type; it cannot encode maps.

## Working with records

Get a store once with `GetStore` and keep it. Every call for the same name returns the same `*AugustStore`. An unknown name returns `nil` and an error.

| Method | What it does |
| --- | --- |
| `Set(id, val) error` | Creates or replaces the record and writes its file. |
| `New(val) (string, error)` | Stores `val` under a new UUID and returns the id. The id is empty when the write fails. |
| `Get(id) (interface{}, error)` | Returns a copy of the record. Errors when the id is not in the store. |
| `GetIds() []string` | Returns every id, in no particular order. |
| `GetAll() (map[string]interface{}, error)` | Returns a copy of every record keyed by id. **Returns an error when the store is empty.** |
| `Delete(id) error` | Removes the record and its file. Errors when the id is not in the store. |
| `Purge() error` | Deletes every record in the store. |
| `ValidateId(id) error` | Checks an id without storing anything. |

### Ids

An id may contain letters, digits, and dashes. Anything else, including spaces, dots, underscores, and path separators, is rejected. The id is the file name, so on case-insensitive file systems (Windows, and macOS by default) `Jane` and `jane` are the same file. Stick to one case.

### Copies

`Get` and `GetAll` return copies, so changing a returned value does not change the store. Call `Set` to save a change:

```go
got, _ := people.Get("john-doe")
p := got.(Person)
p.Age = 31
err := people.Set("john-doe", p)
```

The copy is shallow. A slice, map, or pointer inside your struct still points at the same data the store holds, so do not modify those in place.

## Events

```go
aug.SetEventFunc(func(event, store, id string) {
	// event is "create", "update", or "delete"
})
```

The callback runs after the change is complete, for changes made through the API and for changes picked up from disk. Passing `nil` removes it.

- **Startup.** `Run` reports a `create` for every record it loads. Call `SetEventFunc` after `Run` if you do not want those.
- **Goroutines.** API changes call back on the goroutine that called `Set`, `New`, or `Delete`. Changes from disk call back on August's watcher goroutine, so the callback must be safe to run concurrently with the rest of your program.
- **Re-entry.** No August locks are held during the callback. It may call `GetStore`, `Get`, `Set`, and the rest.
- **Deletes.** By the time a `delete` arrives the record is gone, so `Get` for that id returns an error.
- **Keep it quick.** A slow callback delays the `Set` that triggered it, or holds up later file events.

## Editing files on disk

With `Config_FSNotify` on, you can edit, add, and delete record files while the program runs:

```bash
# Change a record
jq '.age = 20' storage/people/john-doe.json > /tmp/john-doe.json \
  && mv /tmp/john-doe.json storage/people/john-doe.json

# Add a record
echo '{"name": "Sam Roe", "age": 41}' > storage/people/sam-roe.json

# Remove a record
rm storage/people/john-doe.json
```

```go
got, _ := people.Get("john-doe")
fmt.Println(got.(Person).Age) // 20
```

What to expect:

- Changes are applied shortly after the file changes, not instantly. Do not read a record in the same instant you edit its file and expect the new value.
- A file that cannot be parsed, or is empty, is skipped and the record keeps its last good value. Turn on `Config_Verbose` to see why a file was skipped.
- August's own writes are not reported a second time. Saving a file without changing its contents reports nothing.
- New store folders are not discovered. Only registered stores are loaded and watched.
- With `Config_FSNotify` off, outside changes are picked up the next time `Run` loads the files.

## Shutting down

Call `Close` when you are done:

```go
defer aug.Close()
```

`Close` stops the watcher and releases its handles on the store folders. Nothing needs flushing, since every change is already on disk. `Close` is safe to call more than once.

After `Close` the records stay in memory and the stores still read and write. You can change configuration and call `Run` again; `Run` reloads from disk and drops records whose files were removed in the meantime. Calling `Run` while August is already running returns an error.

## Concurrency

An `August` instance and its stores are safe to use from multiple goroutines.

August does not coordinate between processes. Two programs, or two `August` instances, writing the same storage directory can overwrite each other. With `Config_FSNotify` on, each will pick up the other's changes, and the last write to a file wins.

## Limits

- **Everything is in memory.** Every record of every store is loaded by `Run`. This is fine for thousands of records and wrong for millions.
- **No queries or indexes.** Look up by id, or walk `GetIds` / `GetAll` and filter yourself.
- **No transactions.** Each `Set` and `Delete` stands alone. `Purge` stops at the first failure and leaves the remaining records in place.
- **Writes are not atomic.** A file is rewritten in place. If the process dies or the disk fills partway through, that file can be left incomplete; August will skip it on the next load and report why in verbose mode.
- **One type per store.**

## API summary

```go
// Instance
func Init() *August
func (a *August) Config(k AugustConfigOption, v interface{}) error
func (a *August) Verbose()
func (a *August) SetEventFunc(f AugustEventFunc)
func (a *August) Register(name string, exemplar interface{}) error
func (a *August) Run() error
func (a *August) Close() error
func (a *August) GetStore(name string) (*AugustStore, error)

// Encode or decode a value in the configured format
func (a *August) Marshal(input interface{}) ([]byte, error)
func (a *August) Unmarshal(input []byte, output interface{}) error

// Store
func (as *AugustStore) Set(id string, val interface{}) error
func (as *AugustStore) New(val interface{}) (string, error)
func (as *AugustStore) Get(id string) (interface{}, error)
func (as *AugustStore) GetIds() []string
func (as *AugustStore) GetAll() (map[string]interface{}, error)
func (as *AugustStore) Delete(id string) error
func (as *AugustStore) Purge() error
func (as *AugustStore) ValidateId(id string) error

type AugustEventFunc func(event, store, id string)
```

## Development

```bash
go test -race ./...
```

The tests write only to temporary directories.

## Why the name August?

At Sola Fide, we like for anything we make to echo our Christianity, as all the work we do is for Christ's Kingdom.

In the case of August, it is named after Saint Augustine of Hippo.

Saint Augustine was a philosopher and theologian who lived from 354 to 430 AD. He is considered one of the most important figures in the development of Western Christianity and was a major figure in bringing Christianity to dominance in the previously pagan Roman Empire.

![augustine-of-hippo](https://github.com/solafide-dev/august/assets/262524/f381eb80-7ec1-48b7-ad37-cdf1754a080d)

## License

August is released under the [MIT License](LICENSE).
