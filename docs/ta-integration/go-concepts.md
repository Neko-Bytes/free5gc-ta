# Go and backend concepts used here

Each entry: what it is, in a few lines, and where you can see it in our code.

## Code organisation

**Package.** A folder of `.go` files that belong together. Names starting with a capital
letter (`Dial`, `Store`) are visible to other packages; lower-case names (`mapErr`) are private.
→ `tasdk/taconn/` is one package.

**Module.** A tree of packages with one `go.mod` file. The `go.mod` names the module and lists
the other modules it needs, with exact versions.
→ `tasdk/go.mod`, `NFs/udr/go.mod`.

**`replace` in go.mod.** Tells Go to take a module from a local folder instead of the internet.
→ `NFs/udr/go.mod`: `replace github.com/Neko-Bytes/free5gc-ta/tasdk => ../../tasdk`.

**Generated code.** Code written by a tool, here from the TA's `.proto` file. Never edit it;
change the input and run the tool again.
→ `tasdk/pb/*.pb.go`, made by `tasdk/pb/gen.sh`.

## Types

**Struct and methods.** A struct groups fields. A method is a function attached to a type:
`func (c *Conn) Read(...)`. `c` is the receiver, like `this` in other languages.

**Pointer receiver (`*Conn`).** The method works on the original value, not on a copy.
Use it when the method changes the value, or when the value must not be copied (it holds a mutex).

**Interface.** A list of methods. Any type with those methods satisfies the interface
automatically; there is no `implements` keyword.
→ `tastore.Backend`: both `*taconn.Conn` and `*tastore.MemBackend` satisfy it.
→ `var _ Backend = (*MemBackend)(nil)` is a compile-time check: the build fails if they stop matching.

**Interface with unexported methods.** Only the package itself can implement it.
→ `taconn.Auth`: every way of logging in to the TA must live in `taconn`.

## Errors

**Errors are values.** A function returns `(result, error)`. The caller checks `if err != nil`.
Never ignore an error.

**Wrapping with `%w`.** `fmt.Errorf("read auth: %w", err)` adds context but keeps the original
error inside.

**`errors.Is`.** Checks whether an error, or any error wrapped inside it, is a given one:
`errors.Is(err, taconn.ErrUnavailable)`.
→ `taconn/errors.go` (wraps two errors at once: the kind and the gRPC error).

**Sentinel error.** A fixed error value that callers test for: `var ErrNotFound = errors.New("...")`.

## Time and cancellation

**`context.Context`.** Travels through a call chain and carries a deadline and a "stop" signal.
**`context.WithTimeout(ctx, 2*time.Second)`** gives a call at most 2 seconds.
Always `defer cancel()` right after it, so resources are freed.
→ `taconn.Conn.callCtx`.

**`defer`.** Runs a statement when the function returns, whatever the path.
Used for `unlock()`, `cancel()`, `Close()`.

## Concurrency

**Goroutine.** A function running at the same time as others: `go f()`. UDR handles every
HTTP request in its own goroutine, so our code is called by many goroutines at once.

**Data race.** Two goroutines use the same variable at the same time and at least one writes.
The result is random. `go test -race` finds races while tests run.

**`sync.Mutex`.** A lock. `mu.Lock()` waits until no one else holds it; `mu.Unlock()` releases it.
→ `internal/keylock/keylock.go`: one lock per key, so two updates of the same record (tastore) or two writes of one subscriber (provision) take turns.

**`atomic.Pointer`.** A pointer that many goroutines can read and swap safely without a mutex.
→ `tasdkdb.Connector.b`: nil until connected, then set once.

**Immutable after creation.** If no field changes after construction, no lock is needed.
→ `taconn.Conn`: all fields are set in `Dial` and never change.

**`sync.WaitGroup` / `wg.Go(f)`.** Starts goroutines and waits until all have finished (Go 1.25+).
→ `tastore/store_test.go`, `TestUpdateIsSerializedPerKey`.

**Read-modify-write.** Read a value, change it, write it back. If two goroutines do this at
the same time, one change gets lost. Fix: hold a lock for the whole sequence.
→ `tastore.Store.Update`.

## Backend words

**gRPC.** A way to call functions on another program over the network. The `.proto` file
describes the functions and messages. Errors come with a **status code** (e.g. `PERMISSION_DENIED`).

**Retry.** Some failures go away if you try again later (TA still starting);
others never do (wrong identity). `taconn.DialWithRetry` retries only the first kind.

**Idempotent.** Doing it twice has the same effect as doing it once (a read, a PUT of the same
value). Only idempotent calls are safe to repeat blindly. `add_owner` over mTLS is idempotent:
the same DID always gets the same owner, so `taconn.Dial` can retry it.

**Tombstone.** A marker that says "deleted", used when a store cannot really delete. The TA has
no delete, so tasdk writes an empty value as its tombstone, as the TA documents (decisions D42).

**Cache with TTL.** A copy kept in memory for a limited time (time to live), to avoid asking
the database every time. → `directory`, 30 seconds.

**HTTP status codes in Nudr.** 200/204 OK, 201 created, 404 not found, 500 server failure.

## Testing

**Table-driven test.** One list of cases and one loop over them. Adding a case is one line.
→ `taconn/errors_test.go`, `tastore/envelope_test.go`.

**Fake.** A simple in-memory stand-in for a real system, used in tests.
→ `tastore.MemBackend` (fake TA storage), `fakeTA` in `taconn/conn_test.go` (fake gRPC server).

**Build tag.** `//go:build interop` on line 1 excludes a file unless you run
`go test -tags=interop`. → `tasdk/interop/interop_test.go` (needs a real TA).
