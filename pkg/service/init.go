package service

import (
	"context"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/sirupsen/logrus"

	"github.com/free5gc/openapi"
	"github.com/free5gc/openapi/nrf/NFManagement"
	udr_context "github.com/free5gc/udr/internal/context"
	"github.com/free5gc/udr/internal/database/tasdkdb"
	"github.com/free5gc/udr/internal/logger"
	"github.com/free5gc/udr/internal/sbi"
	"github.com/free5gc/udr/internal/sbi/consumer"
	"github.com/free5gc/udr/internal/sbi/processor"
	"github.com/free5gc/udr/pkg/app"
	"github.com/free5gc/udr/pkg/factory"
	"github.com/free5gc/util/metrics"
	"github.com/free5gc/util/metrics/utils"
	// [MONGO REMOVED] "github.com/free5gc/util/mongoapi"

	"github.com/free5gc/udr/internal/ta"
)

type UdrApp struct {
	cfg    *factory.Config
	udrCtx *udr_context.UDRContext

	ctx    context.Context
	cancel context.CancelFunc

	wg            sync.WaitGroup
	sbiServer     *sbi.Server
	metricsServer *metrics.Server
	processor     *processor.Processor
	consumer      *consumer.Consumer
}

var _ app.App = &UdrApp{}

func NewApp(ctx context.Context, cfg *factory.Config, tlsKeyLogPath string) (*UdrApp, error) {
	udr_context.Init()

	udr := &UdrApp{
		cfg:    cfg,
		udrCtx: udr_context.GetSelf(),
		wg:     sync.WaitGroup{},
	}
	udr.ctx, udr.cancel = context.WithCancel(ctx)

	udr.SetLogEnable(cfg.GetLogEnable())
	udr.SetLogLevel(cfg.GetLogLevel())
	udr.SetReportCaller(cfg.GetLogReportCaller())

	processor := processor.NewProcessor(udr)
	udr.processor = processor

	consumer := consumer.NewConsumer(udr)
	udr.consumer = consumer

	udr.sbiServer = sbi.NewServer(udr, tlsKeyLogPath)

	features := map[utils.MetricTypeEnabled]bool{utils.SBI: true}
	customMetrics := make(map[utils.MetricTypeEnabled][]prometheus.Collector)
	if cfg.AreMetricsEnabled() {
		var err error
		if udr.metricsServer, err = metrics.NewServer(
			getInitMetrics(cfg, features, customMetrics), tlsKeyLogPath, logger.InitLog); err != nil {
			return nil, err
		}
	}

	return udr, nil
}

func getInitMetrics(
	cfg *factory.Config,
	features map[utils.MetricTypeEnabled]bool,
	customMetrics map[utils.MetricTypeEnabled][]prometheus.Collector,
) metrics.InitMetrics {
	metricsInfo := metrics.Metrics{
		BindingIPv4: cfg.GetMetricsBindingAddr(),
		Scheme:      cfg.GetMetricsScheme(),
		Namespace:   cfg.GetMetricsNamespace(),
		Port:        cfg.GetMetricsPort(),
		Tls: metrics.Tls{
			Key: cfg.GetMetricsCertKeyPath(),
			Pem: cfg.GetMetricsCertPemPath(),
		},
	}

	return metrics.NewInitMetrics(metricsInfo, "udr", features, customMetrics)
}

func (a *UdrApp) Consumer() *consumer.Consumer {
	return a.consumer
}

func (a *UdrApp) Processor() *processor.Processor {
	return a.processor
}

func (a *UdrApp) Config() *factory.Config {
	return a.cfg
}

func (a *UdrApp) Context() *udr_context.UDRContext {
	return a.udrCtx
}

func (a *UdrApp) SetLogEnable(enable bool) {
	logger.MainLog.Infof("Log enable is set to [%v]", enable)
	if enable && logger.Log.Out == os.Stderr {
		return
	} else if !enable && logger.Log.Out == io.Discard {
		return
	}
	a.cfg.SetLogEnable(enable)
	if enable {
		logger.Log.SetOutput(os.Stderr)
	} else {
		logger.Log.SetOutput(io.Discard)
	}
}

func (a *UdrApp) SetLogLevel(level string) {
	lvl, err := logrus.ParseLevel(level)
	if err != nil {
		logger.MainLog.Warnf("Log level [%s] is invalid", level)
		return
	}
	logger.MainLog.Infof("Log level is set to [%s]", level)
	if lvl == logger.Log.GetLevel() {
		return
	}
	a.cfg.SetLogLevel(level)
	logger.Log.SetLevel(lvl)
}

func (a *UdrApp) SetReportCaller(reportCaller bool) {
	logger.MainLog.Infof("Report Caller is set to [%v]", reportCaller)
	if reportCaller == logger.Log.ReportCaller {
		return
	}
	a.cfg.SetLogReportCaller(reportCaller)
	logger.Log.SetReportCaller(reportCaller)
}

func (u *UdrApp) registerToNrf(ctx context.Context) error {
	udrContext := u.udrCtx

	nrfUri, nfId, err := u.consumer.SendRegisterNFInstance(ctx, udrContext.NrfUri)
	if err != nil {
		return fmt.Errorf("send register NFInstance error[%s]", err.Error())
	}
	udrContext.NrfUri = nrfUri
	udrContext.NfId = nfId

	return nil
}

func (a *UdrApp) deregisterFromNrf() {
	err := a.consumer.SendDeregisterNFInstance()
	if err != nil {
		switch apiErr := err.(type) {
		case openapi.GenericOpenAPIError:
			switch errModel := apiErr.Model().(type) {
			case NFManagement.DeregisterNFInstanceError:
				pd := &errModel.ProblemDetails
				logger.InitLog.Errorf("Deregister NF instance Failed Problem[%+v]", pd)
			case error:
				logger.InitLog.Errorf("Deregister NF instance Error[%+v]", err)
			}
		case error:
			logger.InitLog.Errorf("Deregister NF instance Error[%+v]", err)
		}
		logger.InitLog.Errorf("Deregister NF instance Error[%+v]", err)
	}

	logger.InitLog.Infof("Deregister from NRF successfully")
}

// connectTrustAnchorSDK connects the trust-anchor-sdk connector BEFORE UDR registers at
// NRF: otherwise UDM could find UDR and send requests that can only fail. It keeps
// retrying until it works or UDR is stopped. Other connector types: nothing to do.
// It returns false if UDR must not start.
func (a *UdrApp) connectTrustAnchorSDK() bool {
	c, ok := a.processor.DbConnector.(*tasdkdb.Connector)
	if !ok {
		return true
	}
	tc := a.cfg.Configuration.TrustAnchor // not nil: checked by Configuration.validate
	logger.InitLog.Infof("[tasdk] connecting to trust anchor at %s", tc.Addr)
	err := c.Connect(a.ctx, tasdkdb.Config{
		Addr:              tc.Addr,
		OwnerID:           tc.OwnerID,
		CallTimeout:       tc.CallTimeout,
		PhonebookCacheTTL: tc.PhonebookCacheTTL,
	}, func(attempt int, err error) {
		logger.InitLog.Warnf("[tasdk] trust anchor not reachable yet (attempt %d): %v", attempt, err)
	})
	if err != nil {
		logger.InitLog.Errorf("[tasdk] UDR does not start: %v", err)
		return false
	}
	logger.InitLog.Infof("[tasdk] connected to trust anchor %s", c.TaID())
	return true
}

func (a *UdrApp) Start() {
	if !a.connectTrustAnchorSDK() {
		return
	}

	err := a.registerToNrf(a.ctx)
	if err != nil {
		logger.InitLog.Errorf("register to NRF failed: %v", err)
	} else {
		logger.InitLog.Infof("register to NRF successfully")
	}

	// get config file info
	logger.InitLog.Infoln("Server started")
	config := factory.UdrConfig
	// [MONGO REMOVED] mongodb := config.Configuration.Mongodb

	logger.InitLog.Infof("UDR Config Info: Version[%s] Description[%s]", config.Info.Version, config.Info.Description)

	// Connect to MongoDB
	// [MONGO REMOVED] if err := mongoapi.SetMongoDB(mongodb.Name, mongodb.Url); err != nil {
	// [MONGO REMOVED] 	logger.InitLog.Errorf("UDR start set MongoDB error: %+v", err)
	// [MONGO REMOVED] 	return
	// [MONGO REMOVED] }

	// Connect to Trust Anchor (old "trust-anchor" connector only; "trust-anchor-sdk"
	// connected in connectTrustAnchorSDK above)
	taAddr := "localhost:9000" // default
	if config.Configuration.TrustAnchor != nil && config.Configuration.TrustAnchor.Addr != "" {
		taAddr = config.Configuration.TrustAnchor.Addr
	}
	if config.Configuration.DbConnectorType == "trust-anchor" {
		if err := ta.TaInit(taAddr); err != nil {
			logger.InitLog.Errorf("Trust Anchor initialisation failed: %v. Starting background reconnection...", err)
			go func() {
				for {
					time.Sleep(3 * time.Second)
					if err := ta.TaInit(taAddr); err == nil {
						logger.InitLog.Infof("Trust Anchor reconnected successfully in background!")
						break
					}
				}
			}()
		}
	}

	// Graceful deregister when panic
	defer func() {
		if p := recover(); p != nil {
			logger.InitLog.Errorf("panic: %v\n%s", p, string(debug.Stack()))
			a.deregisterFromNrf()
		}
	}()

	a.sbiServer.Run(&a.wg)
	if a.cfg.AreMetricsEnabled() && a.metricsServer != nil {
		go func() {
			a.metricsServer.Run(&a.wg)
		}()
	}

	a.wg.Add(1)
	go a.listenShutdown(a.ctx)

	a.WaitRoutineStopped()
}

func (a *UdrApp) listenShutdown(ctx context.Context) {
	defer a.wg.Done()

	<-ctx.Done()
	a.terminateProcedure()
}

func (a *UdrApp) Terminate() {
	a.cancel()
}

func (a *UdrApp) terminateProcedure() {
	logger.MainLog.Infof("Terminating UDR...")
	a.CallServerStop()
	a.deregisterFromNrf()

	// Close Trust Anchor connection
	if err := ta.TaClose(); err != nil {
		logger.MainLog.Errorf("Failed to close Trust Anchor client: %v", err)
	}
	if c, ok := a.processor.DbConnector.(*tasdkdb.Connector); ok {
		if err := c.Close(); err != nil {
			logger.MainLog.Errorf("Failed to close Trust Anchor (tasdk) connection: %v", err)
		}
	}
}

func (a *UdrApp) CallServerStop() {
	if a.sbiServer != nil {
		a.sbiServer.Shutdown()
	}

	if a.metricsServer != nil {
		a.metricsServer.Stop()
		logger.MainLog.Infof("UDR Metrics Server terminated")
	}
}

func (a *UdrApp) WaitRoutineStopped() {
	a.wg.Wait()
	logger.MainLog.Infof("UDR terminated")
}
