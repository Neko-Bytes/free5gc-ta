// Package tastore gives the TA's raw bytes a meaning: JSON records, "not found",
// deletion and safe read-modify-write.
//
// Layering:
//
//	Store   (this package: envelope, tombstones, per-key locks)
//	  │ uses
//	Backend (interface: Read / Write / ListCategory on raw bytes)
//	  ├── *taconn.Conn  (the real TA)
//	  └── *MemBackend   (in-memory fake for tests)
//
// Every value is written as an envelope:
//
//	{"tasdk":1,"t":"authSubs","d":{...the record...}}   a record
//	{"tasdk":1,"del":true}                               a deleted record (tombstone)
//
// The TA has no delete call, so deleting means writing a tombstone. Its history stays
// in the TA's audit log.
//
// Values written by the older code (before tasdk) are still readable ("legacy"): raw
// JSON is returned as is, and the old tombstones "" (UDR) and empty bytes (webconsole)
// count as not found. So UDR and webconsole can move to tasdk at different times.
package tastore
