package WebUI

// Subscriber data in the trust anchor (TA), through the shared module tasdk/provision.
// Overview: free5gc/docs/ta-integration/ (README.md, then webconsole.md).
//
// MongoDB stays a second copy for now (dual write): PCF and CHF still read flow rules,
// QoS flows and charging data from MongoDB, and the UI falls back to MongoDB for
// subscribers that are not in the TA.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"sync/atomic"

	"github.com/gin-gonic/gin"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/provision"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/schema"
	"github.com/free5gc/openapi/models"
	"github.com/free5gc/webconsole/backend/logger"
)

// Collections in the TA (tasdk/schema). Same names as the MongoDB collections above.
const (
	taWebAuthColl    = authWebSubsDataColl
	taAuthColl       = authSubsDataColl
	taAmDataColl     = amDataColl
	taSmDataColl     = smDataColl
	taSmfSelColl     = smfSelDataColl
	taAmPolicyColl   = amPolicyDataColl
	taSmPolicyColl   = smPolicyDataColl
	taFlowRuleColl   = flowRuleDataColl
	taQosFlowColl    = qosFlowDataColl
	taChargingColl   = chargingDataColl
	paramServingPlmn = "servingPlmnId"
)

// ErrTaNotConnected: the webconsole has no TA connection (yet).
var ErrTaNotConnected = errors.New("trust anchor not connected")

// errTaInput: the subscriber data from the UI cannot be stored (HTTP 400).
var errTaInput = errors.New("invalid subscriber data")

// taProv is set once the TA connection is up (webui_service connects in the background).
var taProv atomic.Pointer[provision.Provisioner]

// SetTrustAnchor makes the TA available to the handlers. nil disconnects.
func SetTrustAnchor(p *provision.Provisioner) { taProv.Store(p) }

func trustAnchor() (*provision.Provisioner, error) {
	p := taProv.Load()
	if p == nil {
		return nil, ErrTaNotConnected
	}
	return p, nil
}

// TaSaveSubscriber writes the subscriber to the TA. create=true: POST (fails if the
// subscriber exists); create=false: PUT/PATCH (replaces the data, creates if missing).
func TaSaveSubscriber(ctx context.Context, ueId, servingPlmnId string, subsData *SubsData, create bool) error {
	p, err := trustAnchor()
	if err != nil {
		return err
	}
	d, err := taData(servingPlmnId, subsData)
	if err != nil {
		return err
	}
	if create {
		s, err := p.Create(ctx, ueId, d)
		if err != nil {
			return err
		}
		logger.ProcLog.Infof("[TA] created subscriber %s as owner %d", ueId, s.Owner)
		return nil
	}
	created, err := p.Put(ctx, ueId, d)
	if err != nil {
		return err
	}
	logger.ProcLog.Infof("[TA] stored subscriber %s (new: %v)", ueId, created)
	return nil
}

// TaDeleteSubscriber deletes the subscriber from the TA. A subscriber that is not in
// the TA is not an error (it may exist in MongoDB only).
func TaDeleteSubscriber(ctx context.Context, ueId string) error {
	p, err := trustAnchor()
	if err != nil {
		return err
	}
	existed, err := p.Delete(ctx, ueId)
	if err != nil {
		return err
	}
	logger.ProcLog.Infof("[TA] deleted subscriber %s (was in TA: %v)", ueId, existed)
	return nil
}

// taData converts the UI's subscriber into the records that provision writes.
func taData(plmn string, s *SubsData) (provision.Data, error) {
	if s.WebAuthenticationSubscription.PermanentKey == nil { // WebAuthSubToModels would panic
		return provision.Data{}, fmt.Errorf("%w: permanentKey missing", errTaInput)
	}
	authSubs, err := WebAuthSubToModels(s.WebAuthenticationSubscription)
	if err != nil {
		return provision.Data{}, fmt.Errorf("%w: %w", errTaInput, err)
	}
	byPlmn := schema.Params{paramServingPlmn: plmn}

	var d provision.Data
	add := func(coll string, params schema.Params, v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return fmt.Errorf("%w: %s: %w", errTaInput, coll, err)
		}
		d.Records = append(d.Records, provision.Record{Coll: coll, Params: params, Data: b})
		return nil
	}
	if err := errors.Join(
		add(taWebAuthColl, nil, s.WebAuthenticationSubscription),
		add(taAuthColl, nil, authSubs),
		add(taAmDataColl, byPlmn, s.AccessAndMobilitySubscriptionData),
		add(taSmfSelColl, byPlmn, s.SmfSelectionSubscriptionData),
		add(taAmPolicyColl, nil, s.AmPolicyData),
		add(taSmPolicyColl, nil, escapeSmPolicyDnns(s.SmPolicyData)),
		add(taFlowRuleColl, byPlmn, nonNil(s.FlowRules)),
		add(taQosFlowColl, byPlmn, nonNil(s.QosFlows)),
		add(taChargingColl, byPlmn, nonNil(s.ChargingDatas)),
	); err != nil {
		return provision.Data{}, err
	}

	// One smData item per network slice (the UDR lists them all).
	slices := provision.ItemSet{Coll: taSmDataColl, Params: byPlmn, Items: map[string][]byte{}}
	for _, sm := range s.SessionManagementSubscriptionData {
		if sm.SingleNssai == nil {
			return provision.Data{}, fmt.Errorf("%w: session management data without singleNssai", errTaInput)
		}
		b, err := json.Marshal(sm)
		if err != nil {
			return provision.Data{}, fmt.Errorf("%w: smData: %w", errTaInput, err)
		}
		slices.Items[sliceID(*sm.SingleNssai)] = b
	}
	d.Sets = append(d.Sets, slices)
	return d, nil
}

// sliceID is the item ID of a slice: "<sst>-<sd>", or "<sst>" without SD.
func sliceID(s models.Snssai) string {
	if s.Sd == "" {
		return fmt.Sprint(s.Sst)
	}
	return fmt.Sprintf("%d-%s", s.Sst, s.Sd)
}

// escapeSmPolicyDnns returns a copy with "." in DNN keys replaced, as MongoDB stores
// it (dbOperation) and as the UDR expects it. The input is not changed.
func escapeSmPolicyDnns(in models.SmPolicyData) models.SmPolicyData {
	return mapSmPolicyDnns(in, EscapeDnn)
}

func mapSmPolicyDnns(in models.SmPolicyData, f func(string) string) models.SmPolicyData {
	out := in
	if in.SmPolicySnssaiData == nil {
		return out
	}
	out.SmPolicySnssaiData = make(map[string]models.SmPolicySnssaiData, len(in.SmPolicySnssaiData))
	for snssai, data := range in.SmPolicySnssaiData {
		if data.SmPolicyDnnData != nil {
			dnns := make(map[string]models.SmPolicyDnnData, len(data.SmPolicyDnnData))
			for dnn, v := range data.SmPolicyDnnData {
				dnns[f(dnn)] = v
			}
			data.SmPolicyDnnData = dnns
		}
		out.SmPolicySnssaiData[snssai] = data
	}
	return out
}

// nonNil stores an empty list as [] instead of null.
func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// TaGetSubscriber reads the subscriber from the TA. The error wraps
// provision.ErrNotFound if the subscriber is not in the TA.
func TaGetSubscriber(ctx context.Context, ueId, servingPlmnId string) (*SubsData, error) {
	p, err := trustAnchor()
	if err != nil {
		return nil, err
	}
	s, err := p.Lookup(ctx, ueId)
	if err != nil {
		return nil, err
	}
	byPlmn := schema.Params{paramServingPlmn: servingPlmnId}
	out := &SubsData{
		PlmnID:                            servingPlmnId,
		UeId:                              ueId,
		SessionManagementSubscriptionData: []models.SessionManagementSubscriptionData{},
		FlowRules:                         []FlowRule{},
		QosFlows:                          []QosFlow{},
		ChargingDatas:                     []ChargingData{},
	}

	// read fills v from one record. A missing record is fine (the field stays empty);
	// any other error is returned.
	read := func(coll string, params schema.Params, v any) error {
		b, err := s.Get(ctx, coll, params)
		if errors.Is(err, provision.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := json.Unmarshal(b, v); err != nil {
			return fmt.Errorf("TA record %s of %s: %w", coll, ueId, err)
		}
		return nil
	}

	var webAuthFound bool
	if b, err := s.Get(ctx, taWebAuthColl, nil); err == nil {
		if err := json.Unmarshal(b, &out.WebAuthenticationSubscription); err != nil {
			return nil, fmt.Errorf("TA record webAuth of %s: %w", ueId, err)
		}
		webAuthFound = true
	} else if !errors.Is(err, provision.ErrNotFound) {
		return nil, err
	}
	if !webAuthFound {
		// Older data has only the 3GPP form: rebuild the UI form from it.
		var auth models.AuthenticationSubscription
		if err := read(taAuthColl, nil, &auth); err != nil {
			return nil, err
		}
		out.WebAuthenticationSubscription = webAuthFromModel(auth)
	}

	var smPolicy models.SmPolicyData
	if err := errors.Join(
		read(taAmDataColl, byPlmn, &out.AccessAndMobilitySubscriptionData),
		read(taSmfSelColl, byPlmn, &out.SmfSelectionSubscriptionData),
		read(taAmPolicyColl, nil, &out.AmPolicyData),
		read(taSmPolicyColl, nil, &smPolicy),
		read(taFlowRuleColl, byPlmn, &out.FlowRules),
		read(taQosFlowColl, byPlmn, &out.QosFlows),
		read(taChargingColl, byPlmn, &out.ChargingDatas),
	); err != nil {
		return nil, err
	}
	out.SmPolicyData = mapSmPolicyDnns(smPolicy, UnescapeDnn)

	items, err := s.Items(ctx, taSmDataColl, byPlmn)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(items))
	for id := range items {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		var sm models.SessionManagementSubscriptionData
		if err := json.Unmarshal(items[id], &sm); err != nil {
			return nil, fmt.Errorf("TA record smData %q of %s: %w", id, ueId, err)
		}
		out.SessionManagementSubscriptionData = append(out.SessionManagementSubscriptionData, sm)
	}

	// A JSON null in a stored list must not reach the frontend as null.
	out.FlowRules = nonNil(out.FlowRules)
	out.QosFlows = nonNil(out.QosFlows)
	out.ChargingDatas = nonNil(out.ChargingDatas)
	return out, nil
}

func webAuthFromModel(a models.AuthenticationSubscription) WebAuthenticationSubscription {
	w := WebAuthenticationSubscription{
		AuthenticationMethod:          a.AuthenticationMethod,
		PermanentKey:                  &PermanentKey{PermanentKeyValue: a.EncPermanentKey},
		Opc:                           &Opc{OpcValue: a.EncOpcKey},
		AuthenticationManagementField: a.AuthenticationManagementField,
	}
	if a.SequenceNumber != nil {
		w.SequenceNumber = a.SequenceNumber.Sqn
	}
	return w
}

// TaListAllSubscribersIE lists all subscribers in the TA, one row per PLMN (as the
// MongoDB list does). Note: like before, the TA list does not filter by tenant.
func TaListAllSubscribersIE(ctx context.Context) ([]SubsListIE, error) {
	p, err := trustAnchor()
	if err != nil {
		return nil, err
	}
	subs, err := p.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]SubsListIE, 0, len(subs))
	for _, s := range subs {
		amByPlmn, err := s.Each(ctx, taAmDataColl)
		if err != nil {
			return nil, err
		}
		plmns := make([]string, 0, len(amByPlmn))
		for plmn := range amByPlmn {
			plmns = append(plmns, plmn)
		}
		sort.Strings(plmns)
		for _, plmn := range plmns {
			var am models.AccessAndMobilitySubscriptionData
			if err := json.Unmarshal(amByPlmn[plmn], &am); err != nil {
				return nil, fmt.Errorf("TA record amData %s of %s: %w", plmn, s.SUPI, err)
			}
			out = append(out, SubsListIE{PlmnID: plmn, UeId: s.SUPI, Gpsi: getMsisdn(am.Gpsis)})
		}
	}
	return out, nil
}

// taErrorResponse answers a request whose TA step failed. It returns the HTTP status.
func taErrorResponse(c *gin.Context, ueId string, err error) int {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, provision.ErrExists):
		status = http.StatusConflict
	case errors.Is(err, errTaInput), errors.Is(err, provision.ErrBadData):
		status = http.StatusBadRequest
	case errors.Is(err, ErrTaNotConnected):
		status = http.StatusServiceUnavailable
	}
	logger.ProcLog.Errorf("[TA] subscriber %s: %v", ueId, err)
	if status == http.StatusConflict {
		c.JSON(status, gin.H{"cause": ueId + " already exists"})
	} else {
		c.JSON(status, gin.H{"cause": "trust anchor: " + err.Error()})
	}
	return status
}
