package webui_service

import (
	"context"
	"fmt"
	"time"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/didservice"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/directory"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/provision"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/taconn"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/tastore"

	"github.com/free5gc/webconsole/backend/WebUI"
	"github.com/free5gc/webconsole/backend/factory"
	"github.com/free5gc/webconsole/backend/logger"
)

const (
	taRetryInterval = 2 * time.Second
)

// startTrustAnchor connects to the TA in the background. Until it is connected, the
// UI still works with MongoDB, and subscriber changes answer 503.
func (a *WebuiApp) startTrustAnchor() {
	cfg, owners, err := taSetup()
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
		WebUI.SetTrustAnchor(provision.New(owners, store, dir, provision.Options{}))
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

// taSetup reads the TA connection and the home DID settings from webuicfg.yaml.
func taSetup() (taconn.Config, *provision.HomeDIDs, error) {
	cfg, err := taConfig()
	if err != nil {
		return taconn.Config{}, nil, err
	}
	owners, err := homeDIDs(cfg)
	return cfg, owners, err
}

// homeDIDs creates subscriber owners with home DIDs through the DID service and the core
// enrollment key (TA doc free5gc-ta-tandem-integration.md, step 2).
func homeDIDs(ta taconn.Config) (*provision.HomeDIDs, error) {
	t := factory.WebuiConfig.Configuration.TrustAnchor
	dids, err := didservice.New(t.DIDService, 0)
	if err != nil {
		return nil, err
	}
	key, err := taconn.LoadKeyFile(t.EnrollmentKeyFile)
	if err != nil {
		return nil, fmt.Errorf("core enrollment key: %w", err)
	}
	return provision.NewHomeDIDs(provision.HomeDIDsConfig{
		DIDService:    dids,
		TA:            taconn.Config{Addr: ta.Addr, CallTimeout: ta.CallTimeout},
		EnrollmentKey: key,
		TADID:         t.TADID,
	})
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
