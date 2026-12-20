package webui_service

import (
	"context"
	"fmt"
	"time"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/directory"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/provision"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/taconn"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/tastore"

	"github.com/free5gc/util/mongoapi"
	"github.com/free5gc/webconsole/backend/WebUI"
	"github.com/free5gc/webconsole/backend/factory"
	"github.com/free5gc/webconsole/backend/logger"
)

const (
	taRetryInterval = 2 * time.Second
	// migrationConnectTimeout bounds how long the migration waits for the TA.
	migrationConnectTimeout = time.Minute
)

// startTrustAnchor connects to the TA in the background. Until it is connected, the
// UI still works with MongoDB, and subscriber changes answer 503.
func (a *WebuiApp) startTrustAnchor() {
	cfg, err := taConfig()
	if err != nil {
		logger.InitLog.Errorf("[TA] no trust anchor connection: %v. Subscriber changes answer 503.", err)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.taCancel = cancel
	a.taDone = make(chan struct{})

	go func() {
		defer close(a.taDone)
		logger.InitLog.Infof("[TA] connecting to trust anchor at %s as %s",
			cfg.Addr, factory.WebuiConfig.Configuration.TrustAnchor.DID)
		conn, dialErr := taconn.DialWithRetry(ctx, cfg, taRetryInterval, func(attempt int, err error) {
			logger.InitLog.Warnf("[TA] trust anchor not reachable yet (attempt %d): %v", attempt, err)
		})
		if dialErr != nil {
			logger.InitLog.Errorf("[TA] no trust anchor connection: %v. Subscriber changes answer 503.", dialErr)
			return
		}
		store := tastore.New(conn)
		dir := directory.New(store, conn.OwnerID(), directory.Options{})
		a.taConn = conn
		WebUI.SetTrustAnchor(provision.New(conn, store, dir, provision.Options{}))
		logger.InitLog.Infof("[TA] connected to trust anchor %s as owner %d", conn.TaID(), conn.OwnerID())
	}()
}

// taConfig is the TA connection from webuicfg.yaml (trustAnchor is required, see
// factory Configuration.validate).
func taConfig() (taconn.Config, error) {
	ta := factory.WebuiConfig.Configuration.TrustAnchor
	auth, err := ta.Auth()
	if err != nil {
		return taconn.Config{}, fmt.Errorf("trust anchor identity: %w", err)
	}
	return taconn.Config{Addr: ta.Addr, Auth: auth, CallTimeout: ta.CallTimeout}, nil
}

// RunMigration copies the MongoDB-only subscribers into the TA once, then returns
// (decisions D37; WebUI/ta_migrate.go). It does not start the web server.
func RunMigration(dryRun bool) error {
	mongodb := factory.WebuiConfig.Configuration.Mongodb
	if err := mongoapi.SetMongoDB(mongodb.Name, mongodb.Url); err != nil {
		return fmt.Errorf("mongodb: %w", err)
	}
	cfg, err := taConfig()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), migrationConnectTimeout)
	defer cancel()
	logger.InitLog.Infof("[TA migration] connecting to trust anchor at %s", cfg.Addr)
	conn, err := taconn.DialWithRetry(ctx, cfg, taRetryInterval, func(attempt int, err error) {
		logger.InitLog.Warnf("[TA migration] trust anchor not reachable yet (attempt %d): %v", attempt, err)
	})
	if err != nil {
		return fmt.Errorf("trust anchor: %w", err)
	}
	defer func() {
		if cerr := conn.Close(); cerr != nil {
			logger.InitLog.Warnf("[TA migration] close: %v", cerr)
		}
	}()
	store := tastore.New(conn)
	dir := directory.New(store, conn.OwnerID(), directory.Options{})
	WebUI.SetTrustAnchor(provision.New(conn, store, dir, provision.Options{}))
	defer WebUI.SetTrustAnchor(nil)

	// No overall deadline: every TA call has its own (callTimeout).
	rep, err := WebUI.MigrateMongoToTA(context.Background(), dryRun)
	logger.InitLog.Infof("[TA migration] dry run: %v; rows copied: %d, in the TA already: %d, "+
		"skipped (earlier run): %d, failed: %d", dryRun, rep.Copied, rep.InTA, rep.Skipped, rep.Failed)
	return err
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
