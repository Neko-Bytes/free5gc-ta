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

	"github.com/Neko-Bytes/free5gc-ta/tasdk/provision"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/schema"
	"github.com/gin-gonic/gin"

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

// ErrTaNotConnected means that the webconsole has no TA connection (yet).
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
// subscriber exists); create=false: PUT (replaces the data, creates if missing).
// Logs carry the TA owner, never the SUPI (CLAUDE.md: no subscriber identifiers in logs).
func TaSaveSubscriber(ctx context.Context, ueId, servingPlmnId string, subsData *SubsData, create bool) error {
	d, err := taData(servingPlmnId, subsData)
	if err != nil {
		return err
	}
	return taStore(ctx, ueId, d, create)
}

// patchColls are the collections PatchSubscriberByID changes in MongoDB. A PATCH leaves
// flow rules, QoS flows and charging data as they are, so the TA must too.
var patchColls = map[string]bool{
	taWebAuthColl: true, taAuthColl: true, taAmDataColl: true, taSmfSelColl: true,
	taAmPolicyColl: true, taSmPolicyColl: true, taSmDataColl: true,
}

// TaPatchSubscriber writes the records that a PATCH changes (patchColls) and keeps the
// others. Like the MongoDB side, the PATCH body must hold complete records.
func TaPatchSubscriber(ctx context.Context, ueId, servingPlmnId string, subsData *SubsData) error {
	d, err := taData(servingPlmnId, subsData)
	if err != nil {
		return err
	}
	var keep []provision.Record
	for _, r := range d.Records {
		if patchColls[r.Coll] {
			keep = append(keep, r)
		}
	}
	d.Records = keep
	return taStore(ctx, ueId, d, false)
}

func taStore(ctx context.Context, ueId string, d provision.Data, create bool) error {
	p, err := trustAnchor()
	if err != nil {
		return err
	}
	if create {
		s, cerr := p.Create(ctx, ueId, d)
		if cerr != nil {
			return cerr
		}
		logger.ProcLog.Infof("[TA] created a subscriber as owner %d", s.Owner)
		return nil
	}
	created, err := p.Put(ctx, ueId, d)
	if err != nil {
		return err
	}
	logger.ProcLog.Infof("[TA] stored a subscriber (new: %v)", created)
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
	logger.ProcLog.Infof("[TA] deleted a subscriber (was in TA: %v)", existed)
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
		b, merr := json.Marshal(v)
		if merr != nil {
			return fmt.Errorf("%w: %s: %w", errTaInput, coll, merr)
		}
		d.Records = append(d.Records, provision.Record{Coll: coll, Params: params, Data: b})
		return nil
	}
	if jerr := errors.Join(
		add(taWebAuthColl, nil, s.WebAuthenticationSubscription),
		add(taAuthColl, nil, authSubs),
		add(taAmDataColl, byPlmn, s.AccessAndMobilitySubscriptionData),
		add(taSmfSelColl, byPlmn, s.SmfSelectionSubscriptionData),
		add(taAmPolicyColl, nil, s.AmPolicyData),
		add(taSmPolicyColl, nil, escapeSmPolicyDnns(s.SmPolicyData)),
		add(taFlowRuleColl, byPlmn, nonNil(s.FlowRules)),
		add(taQosFlowColl, byPlmn, nonNil(s.QosFlows)),
		add(taChargingColl, byPlmn, nonNil(s.ChargingDatas)),
	); jerr != nil {
		return provision.Data{}, jerr
	}

	// One smData item per network slice (the UDR lists them all).
	slices := provision.ItemSet{Coll: taSmDataColl, Params: byPlmn, Items: map[string][]byte{}}
	for _, sm := range s.SessionManagementSubscriptionData {
		if sm.SingleNssai == nil {
			return provision.Data{}, fmt.Errorf("%w: session management data without singleNssai", errTaInput)
		}
		b, merr := json.Marshal(sm)
		if merr != nil {
			return provision.Data{}, fmt.Errorf("%w: smData: %w", errTaInput, merr)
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
		b, gerr := s.Get(ctx, coll, params)
		if errors.Is(gerr, provision.ErrNotFound) {
			return nil
		}
		if gerr != nil {
			return gerr
		}
		if uerr := json.Unmarshal(b, v); uerr != nil {
			return fmt.Errorf("TA record %s: %w", coll, uerr)
		}
		return nil
	}

	var webAuthFound bool
	if b, gerr := s.Get(ctx, taWebAuthColl, nil); gerr == nil {
		if uerr := json.Unmarshal(b, &out.WebAuthenticationSubscription); uerr != nil {
			return nil, fmt.Errorf("TA record webAuth: %w", uerr)
		}
		webAuthFound = true
	} else if !errors.Is(gerr, provision.ErrNotFound) {
		return nil, gerr
	}
	if !webAuthFound {
		// Older data has only the 3GPP form: rebuild the UI form from it.
		var auth models.AuthenticationSubscription
		if rerr := read(taAuthColl, nil, &auth); rerr != nil {
			return nil, rerr
		}
		out.WebAuthenticationSubscription = webAuthFromModel(auth)
	}

	var smPolicy models.SmPolicyData
	if jerr := errors.Join(
		read(taAmDataColl, byPlmn, &out.AccessAndMobilitySubscriptionData),
		read(taSmfSelColl, byPlmn, &out.SmfSelectionSubscriptionData),
		read(taAmPolicyColl, nil, &out.AmPolicyData),
		read(taSmPolicyColl, nil, &smPolicy),
		read(taFlowRuleColl, byPlmn, &out.FlowRules),
		read(taQosFlowColl, byPlmn, &out.QosFlows),
		read(taChargingColl, byPlmn, &out.ChargingDatas),
	); jerr != nil {
		return nil, jerr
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
		if uerr := json.Unmarshal(items[id], &sm); uerr != nil {
			return nil, fmt.Errorf("TA record smData %q: %w", id, uerr)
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
// MongoDB list does). It does not know tenants: filter it with taRowsForTenant.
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
		amByPlmn, eerr := s.Each(ctx, taAmDataColl)
		if eerr != nil {
			return nil, eerr
		}
		plmns := make([]string, 0, len(amByPlmn))
		for plmn := range amByPlmn {
			plmns = append(plmns, plmn)
		}
		sort.Strings(plmns)
		for _, plmn := range plmns {
			var am models.AccessAndMobilitySubscriptionData
			if uerr := json.Unmarshal(amByPlmn[plmn], &am); uerr != nil {
				return nil, fmt.Errorf("TA record amData %s (owner %d): %w", plmn, s.Owner, uerr)
			}
			out = append(out, SubsListIE{PlmnID: plmn, UeId: s.SUPI, Gpsi: getMsisdn(am.Gpsis)})
		}
	}
	return out, nil
}

// subsKey identifies one row of the subscriber list (a subscriber in one PLMN).
func subsKey(ueId, plmn string) string { return ueId + "/" + plmn }

// taRowsForTenant keeps the TA rows the user may see. Tenants are management data and
// live in MongoDB only (amData "tenantId", decisions D30), so a TA row without a MongoDB
// row is visible to admins only (fail closed). inTA names every TA row, visible or not.
func taRowsForTenant(taRows []SubsListIE, amDataList []map[string]interface{}, isAdmin bool,
	tenantId string,
) (rows []SubsListIE, inTA map[string]bool) {
	tenantOf := make(map[string]interface{}, len(amDataList))
	for _, am := range amDataList {
		ue, _ := am["ueId"].(string)
		plmn, _ := am["servingPlmnId"].(string)
		tenantOf[subsKey(ue, plmn)] = am["tenantId"]
	}
	rows = make([]SubsListIE, 0, len(taRows))
	inTA = make(map[string]bool, len(taRows))
	for _, r := range taRows {
		k := subsKey(r.UeId, r.PlmnID)
		inTA[k] = true
		if t, ok := tenantOf[k].(string); isAdmin || (ok && t == tenantId) {
			rows = append(rows, r)
		}
	}
	return rows, inTA
}

// taErrorResponse answers a request whose TA step failed. It returns the HTTP status.
// The answer and the log carry no SUPI and no internal error text (owner IDs, gRPC
// details); the 409 text repeats only the ueId the client sent.
func taErrorResponse(c *gin.Context, ueId string, err error) int {
	status, cause := http.StatusInternalServerError, "trust anchor error"
	switch {
	case errors.Is(err, provision.ErrExists):
		status, cause = http.StatusConflict, ueId+" already exists"
	case errors.Is(err, errTaInput), errors.Is(err, provision.ErrBadData):
		status, cause = http.StatusBadRequest, err.Error() // input errors name fields, not identifiers
	case errors.Is(err, ErrTaNotConnected):
		status, cause = http.StatusServiceUnavailable, "trust anchor not connected"
	}
	logger.ProcLog.Errorf("[TA] %s: %d: %v", c.FullPath(), status, err)
	c.JSON(status, gin.H{"cause": cause})
	return status
}
