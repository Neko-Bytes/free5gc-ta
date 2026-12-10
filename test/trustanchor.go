package test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/directory"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/provision"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/taconn"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/tastore"

	webui "github.com/free5gc/webconsole/backend/WebUI"
)

// The trust anchor the tests use: its legacy listener, as in config/udrcfg.yaml.
const (
	TaAddr    = "127.0.0.1:9000"
	TaOwnerID = 1
)

// taSeedTimeout limits connecting and seeding one UE.
const taSeedTimeout = 30 * time.Second

var taSeed struct {
	once sync.Once
	err  error
}

// connectTA connects once per test process and hands the connection to the webconsole
// code, so the tests provision subscribers exactly as the webconsole does.
// shortcut: the connection is never closed, it ends with the test process.
func connectTA() error {
	taSeed.once.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), taSeedTimeout)
		defer cancel()
		conn, err := taconn.Dial(ctx, taconn.Config{Addr: TaAddr, Auth: taconn.LegacyAuth{OwnerID: TaOwnerID}})
		if err != nil {
			taSeed.err = fmt.Errorf("connect to trust anchor %s: %w", TaAddr, err)
			return
		}
		store := tastore.New(conn)
		// Cache off: a deleted SUPI must not be found again by its old owner.
		dir := directory.New(store, conn.OwnerID(), directory.Options{CacheTTL: -1})
		webui.SetTrustAnchor(provision.New(conn, store, dir, provision.Options{}))
	})
	return taSeed.err
}

// ueSubsData is the UE as the webconsole UI would submit it, with the same values
// InsertUeToMongoDB writes into MongoDB.
func ueSubsData(ue *RanUeContext, servingPlmnId string) *webui.SubsData {
	a := ue.AuthenticationSubs
	sqn := ""
	if a.SequenceNumber != nil {
		sqn = a.SequenceNumber.Sqn
	}
	return &webui.SubsData{
		PlmnID: servingPlmnId,
		UeId:   ue.Supi,
		WebAuthenticationSubscription: webui.WebAuthenticationSubscription{
			AuthenticationMethod:          a.AuthenticationMethod,
			PermanentKey:                  &webui.PermanentKey{PermanentKeyValue: a.EncPermanentKey},
			Opc:                           &webui.Opc{OpcValue: a.EncOpcKey},
			SequenceNumber:                sqn,
			AuthenticationManagementField: a.AuthenticationManagementField,
		},
		AccessAndMobilitySubscriptionData: GetAccessAndMobilitySubscriptionData(),
		SessionManagementSubscriptionData: GetSessionManagementSubscriptionData(),
		SmfSelectionSubscriptionData:      GetSmfSelectionSubscriptionData(),
		AmPolicyData:                      GetAmPolicyData(),
		SmPolicyData:                      GetSmPolicyData(),
		FlowRules:                         GetFlowRuleData(),
		QosFlows:                          GetQosFlowData(),
		ChargingDatas:                     GetChargingData(),
	}
}

// InsertUeToTA provisions the UE in the trust anchor through the webconsole's code path.
// An existing subscriber is replaced (left over from an aborted run).
func InsertUeToTA(t *testing.T, ue *RanUeContext, servingPlmnId string) {
	t.Helper()
	if err := connectTA(); err != nil {
		t.Fatalf("InsertUeToTA %s: %v", ue.Supi, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), taSeedTimeout)
	defer cancel()
	if err := webui.TaSaveSubscriber(ctx, ue.Supi, servingPlmnId, ueSubsData(ue, servingPlmnId), false, ""); err != nil {
		t.Fatalf("InsertUeToTA %s: %v", ue.Supi, err)
	}
}

// DelUeFromTA deletes the UE from the trust anchor. A missing UE is not an error.
func DelUeFromTA(t *testing.T, ue *RanUeContext) {
	t.Helper()
	if err := connectTA(); err != nil {
		t.Fatalf("DelUeFromTA %s: %v", ue.Supi, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), taSeedTimeout)
	defer cancel()
	if err := webui.TaDeleteSubscriber(ctx, ue.Supi); err != nil {
		t.Fatalf("DelUeFromTA %s: %v", ue.Supi, err)
	}
}
