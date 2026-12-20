// Package tastore gives the TA's raw bytes a meaning: JSON records, "not found",
// deletion and safe read-modify-write.
//
// Layering:
//
//	Store   (this package: envelope, deletes, per-key locks)
//	  │ uses
//	Backend (interface: Read / Write / ListCategory on raw bytes)
//	  ├── *taconn.Conn  (the real TA)
//	  └── *MemBackend   (in-memory fake for tests)
//
// Every value is written as an envelope:
//
//	{"tasdk":1,"t":"authSubs","d":{...the record...}}   a record
//
// The TA has no delete call: deleting writes an empty value, as the TA documents
// (decisions D42). Its history stays in the TA's audit log. Any other value is
// ErrBadValue: tasdk is the only writer of these keys (the pre-tasdk forms were
// dropped in PLAN.md 9.8).
package tastore
