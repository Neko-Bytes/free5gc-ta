// Package taconn is the lowest layer of tasdk: one gRPC connection to a trust anchor (TA).
//
// It does three things and nothing else:
//
//  1. Connect and identify the caller (Auth: MTLSAuth, the TA's mTLS listener).
//  2. Give every call a deadline (Config.CallTimeout), so a slow TA cannot block a
//     Nudr request forever.
//  3. Turn gRPC status codes into a few error kinds (ErrUnavailable, ErrDenied, ...)
//     that the layers above can test with errors.Is.
//
// It knows nothing about subscribers, JSON or free5gc. Values are plain bytes.
// The layer above, tastore, gives them a meaning.
//
// Typical use:
//
//	auth, err := taconn.MTLSConfig{KeyFile: "udr.pem", DID: coreDID, TADID: taDID}.Auth()
//	if err != nil { ... }
//	conn, err := taconn.DialWithRetry(ctx, taconn.Config{Addr: "trust-anchor:9443", Auth: auth},
//		2*time.Second, nil)
//	if err != nil { ... }
//	defer conn.Close()
//	val, err := conn.Read(ctx, taconn.Location{Owner: 7, Category: 0x03, Key: "auth"})
package taconn
