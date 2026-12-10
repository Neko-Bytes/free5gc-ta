package webui_service

import (
	"context"
	"time"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/directory"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/provision"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/taconn"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/tastore"

	"github.com/free5gc/webconsole/backend/WebUI"
	"github.com/free5gc/webconsole/backend/factory"
	"github.com/free5gc/webconsole/backend/logger"
)

const (
	defaultTaAddr    = "127.0.0.1:9000"
	defaultTaOwnerID = 1
	taRetryInterval  = 2 * time.Second
)

// startTrustAnchor connects to the TA in the background. Until it is connected, the
// UI still works with MongoDB, and subscriber changes answer 503.
func (a *WebuiApp) startTrustAnchor() {
	cfg := taconn.Config{Addr: defaultTaAddr, Auth: taconn.LegacyAuth{OwnerID: defaultTaOwnerID}}
	if ta := factory.WebuiConfig.Configuration.TrustAnchor; ta != nil {
		if ta.Addr != "" {
			cfg.Addr = ta.Addr
		}
		if ta.OwnerID != 0 {
			cfg.Auth = taconn.LegacyAuth{OwnerID: ta.OwnerID}
		}
		cfg.CallTimeout = ta.CallTimeout
	}

	ctx, cancel := context.WithCancel(context.Background())
	a.taCancel = cancel
	a.taDone = make(chan struct{})

	go func() {
		defer close(a.taDone)
		logger.InitLog.Infof("[TA] connecting to trust anchor at %s", cfg.Addr)
		conn, err := taconn.DialWithRetry(ctx, cfg, taRetryInterval, func(attempt int, err error) {
			logger.InitLog.Warnf("[TA] trust anchor not reachable yet (attempt %d): %v", attempt, err)
		})
		if err != nil {
			logger.InitLog.Errorf("[TA] no trust anchor connection: %v. Subscriber changes answer 503.", err)
			return
		}
		store := tastore.New(conn)
		dir := directory.New(store, conn.OwnerID(), directory.Options{})
		a.taConn = conn
		WebUI.SetTrustAnchor(provision.New(conn, store, dir, provision.Options{}))
		logger.InitLog.Infof("[TA] connected to trust anchor %s as owner %d", conn.TaID(), conn.OwnerID())
	}()
}

// stopTrustAnchor stops a running connect attempt and closes the connection.
func (a *WebuiApp) stopTrustAnchor() {
	if a.taCancel == nil {
		return
	}
	a.taCancel()
	<-a.taDone // after this, a.taConn is no longer written
	WebUI.SetTrustAnchor(nil)
	if a.taConn != nil {
		if err := a.taConn.Close(); err != nil {
			logger.MainLog.Warnf("[TA] close: %v", err)
		}
	}
}
