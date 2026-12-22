package WebUI

// Subscriber data in the trust anchor (TA), through the shared module tasdk/provision.
// Overview: free5gc/docs/ta-integration/ (README.md, then webconsole.md).
//
// The TA is the only store of subscriber data (decisions D34-D37): the MongoDB writes
// and reads of subscriber data are commented out ([MONGO REMOVED]). MongoDB keeps the
// webconsole's management data (users, tenants, profiles) and PCF's per-session
// charging rows.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"sync/atomic"

	"github.com/Neko-Bytes/free5gc-ta/tasdk/policydata"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/provision"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/schema"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/taconn"
	"github.com/Neko-Bytes/free5gc-ta/tasdk/tastore"
	jsonpatch "github.com/evanphx/json-patch/v5"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"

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
	taTenantColl     = "webconsole.tenant" // {"tenantId": ...}; decisions D35
	paramServingPlmn = "servingPlmnId"
)

// msisdnPrefix starts a GPSI of the MSISDN kind (TS 29.571); alone it means "no GPSI".
const msisdnPrefix = "msisdn-"

// unreadablePlmn is the PLMN column of a subscriber whose data the core cannot read. The
// row must exist: it is the operator's way to delete the subscriber.
const unreadablePlmn = "unreadable"

// incompletePlmn is the PLMN column of a subscriber without data: a delete stopped halfway.
// The row lets the user delete it again; without it, only a 409 on POST showed that it exists.
const incompletePlmn = "incomplete"

// errTaRecord: a TA record does not hold the JSON the webconsole expects.
var errTaRecord = errors.New("unreadable TA record")

// taUnreadable reports whether err concerns this one subscriber's data and not the TA: the
// owner withdrew the core's link, or wrote its own format. Lists skip such a subscriber.
func taUnreadable(err error) bool {
	return errors.Is(err, taconn.ErrDenied) || errors.Is(err, tastore.ErrBadValue) || errors.Is(err, errTaRecord)
}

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
// tenantId is the tenant of the user who writes ("": no tenant record is written).
// The GPSI is the first MSISDN of amData.gpsis; none removes a stored one, as the
// MongoDB identity map did (identityDataOperation).
// Logs carry the TA owner, never the SUPI (CLAUDE.md: no subscriber identifiers in logs).
func TaSaveSubscriber(ctx context.Context, ueId, servingPlmnId string, subsData *SubsData, create bool,
	tenantId string,
) error {
	d, err := taData(servingPlmnId, subsData, tenantId)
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

// TaPatchSubscriber merges the records that a PATCH changes (patchColls) into the stored
// ones (RFC 7396 merge patch, as MongoDB's RestfulAPIMergePatch did) and keeps the others.
// The slices (smData) are replaced, as the MongoDB PATCH deleted and re-added them.
func TaPatchSubscriber(ctx context.Context, ueId, servingPlmnId string, subsData *SubsData) error {
	d, err := taData(servingPlmnId, subsData, "")
	if err != nil {
		return err
	}
	d.GPSI = nil // PATCH never changed the identity map

	var keep []provision.Record
	for _, r := range d.Records {
		if patchColls[r.Coll] {
			keep = append(keep, r)
		}
	}
	d.Records = keep
	p, err := trustAnchor()
	if err != nil {
		return err
	}
	if err = p.Patch(ctx, ueId, d, mergePatch); err != nil {
		return err
	}
	logger.ProcLog.Infoln("[TA] patched a subscriber")
	return nil
}

// mergePatch applies an RFC 7396 merge patch; no stored record: the patch is the record.
func mergePatch(current, patch []byte) ([]byte, error) {
	if current == nil {
		return patch, nil
	}
	return jsonpatch.MergePatch(current, patch)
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
func taData(plmn string, s *SubsData, tenantId string) (provision.Data, error) {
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
	if tenantId != "" {
		if aerr := add(taTenantColl, nil, taTenant{TenantId: tenantId}); aerr != nil {
			return provision.Data{}, aerr
		}
	}
	gpsi := getMsisdn(s.AccessAndMobilitySubscriptionData.Gpsis)
	if gpsi == msisdnPrefix {
		// The UI sends "msisdn-" for an empty GPSI field; upstream validate() treated it as
		// no GPSI too. Indexed, it would make every such subscriber a "duplicate gpsi".
		gpsi = ""
	}
	d.GPSI = &gpsi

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

	var auth models.AuthenticationSubscription
	if rerr := read(taAuthColl, nil, &auth); rerr != nil {
		return nil, rerr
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
		out.WebAuthenticationSubscription = webAuthFromModel(auth)
	} else if auth.SequenceNumber != nil && auth.SequenceNumber.Sqn != "" {
		// UDR advances the SQN in authSubs only. The UI sends the whole form back on save, so
		// the provisioned SQN of webAuth would reset it. (An authentication between load and
		// save is still undone; the UE then resynchronises.)
		out.WebAuthenticationSubscription.SequenceNumber = auth.SequenceNumber.Sqn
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

// tenantOf returns the tenant ID in the login token's claims, or "".
func tenantOf(claims map[string]interface{}) string {
	t, _ := claims["tenantId"].(string)
	return t
}

// requireLogin returns the claims of the request's login token, or answers 401.
func requireLogin(c *gin.Context) (jwt.MapClaims, bool) {
	claims, err := ParseJWT(c.GetHeader("Token"))
	if err != nil {
		logger.ProcLog.Warnf("%s: %v", c.FullPath(), err)
		c.JSON(http.StatusUnauthorized, gin.H{"cause": "Illegal Token (Relogin required)!"})
		return nil, false
	}
	return claims, true
}

// maySeeSubscriber checks the by-ID routes like taRowsForTenant checks the list: admins may
// use every subscriber, others those of their tenant. If not ok, it has answered; a
// subscriber of another tenant answers 404, like one that does not exist.
func maySeeSubscriber(c *gin.Context, claims jwt.MapClaims, supi string) (exists, ok bool) {
	p, err := trustAnchor()
	if err != nil {
		taErrorResponse(c, supi, err)
		return false, false
	}
	s, err := p.Lookup(c.Request.Context(), supi)
	if errors.Is(err, provision.ErrNotFound) {
		return false, true
	}
	if err != nil {
		taErrorResponse(c, supi, err)
		return false, false
	}
	if claims["email"] == "admin" { // as CheckAuth; first, so that admins can delete an unreadable subscriber
		return true, true
	}
	tenant, err := taTenantOf(c.Request.Context(), s)
	if err != nil {
		taErrorResponse(c, supi, err)
		return true, false
	}
	if tenant == "" || tenant != tenantOf(claims) {
		c.JSON(http.StatusNotFound, gin.H{"cause": "subscriber not found"})
		return true, false
	}
	return true, true
}

type taTenant struct {
	TenantId string `json:"tenantId"`
}

// taRow is one row of the subscriber list with the subscriber's tenant.
type taRow struct {
	SubsListIE
	tenantId string
}

// TaListAllSubscribersIE lists all subscribers in the TA, one row per PLMN (as the
// MongoDB list did), for all tenants. Handlers filter with taRowsForTenant.
func TaListAllSubscribersIE(ctx context.Context) ([]SubsListIE, error) {
	rows, err := taListRows(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]SubsListIE, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.SubsListIE)
	}
	return out, nil
}

func taListRows(ctx context.Context) ([]taRow, error) {
	p, err := trustAnchor()
	if err != nil {
		return nil, err
	}
	subs, err := p.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]taRow, 0, len(subs))
	for _, s := range subs {
		rows, tenant, rerr := taRowsOf(ctx, s)
		if taUnreadable(rerr) {
			logger.ProcLog.Warnf("[TA] subscriber list: owner %d: %v", s.Owner, rerr)
			rows = []taRow{{SubsListIE{PlmnID: unreadablePlmn, UeId: s.SUPI}, tenant}}
		} else if rerr != nil {
			return nil, rerr
		}
		out = append(out, rows...)
	}
	return out, nil
}

// taRowsOf returns the list rows of one subscriber. tenant is set also with an error, if
// it could be read.
func taRowsOf(ctx context.Context, s provision.Subscriber) (rows []taRow, tenant string, err error) {
	tenant, err = taTenantOf(ctx, s)
	if err != nil {
		return nil, "", err
	}
	amByPlmn, err := s.Each(ctx, taAmDataColl)
	if err != nil {
		return nil, tenant, err
	}
	for _, plmn := range sortedKeys(amByPlmn) {
		var am models.AccessAndMobilitySubscriptionData
		if uerr := json.Unmarshal(amByPlmn[plmn], &am); uerr != nil {
			return nil, tenant, fmt.Errorf("%w: amData %s (owner %d): %w", errTaRecord, plmn, s.Owner, uerr)
		}
		rows = append(rows, taRow{SubsListIE{PlmnID: plmn, UeId: s.SUPI, Gpsi: getMsisdn(am.Gpsis)}, tenant})
	}
	if len(rows) == 0 {
		rows = []taRow{{SubsListIE{PlmnID: incompletePlmn, UeId: s.SUPI}, tenant}}
	}
	return rows, tenant, nil
}

func taTenantOf(ctx context.Context, s provision.Subscriber) (string, error) {
	b, err := s.Get(ctx, taTenantColl, nil)
	if errors.Is(err, provision.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var t taTenant
	if err = json.Unmarshal(b, &t); err != nil {
		return "", fmt.Errorf("%w: tenant (owner %d): %w", errTaRecord, s.Owner, err)
	}
	return t.TenantId, nil
}

// taRowsForTenant keeps the rows the user may see: admins see all, others the rows of
// their tenant. A subscriber without a tenant record is visible to admins only.
func taRowsForTenant(rows []taRow, isAdmin bool, tenantId string) []SubsListIE {
	out := make([]SubsListIE, 0, len(rows))
	for _, r := range rows {
		if isAdmin || (r.tenantId != "" && r.tenantId == tenantId) {
			out = append(out, r.SubsListIE)
		}
	}
	return out
}

// taSupisOfTenant returns the SUPIs of the tenant's subscribers. It reads every subscriber.
func taSupisOfTenant(ctx context.Context, tenantId string) (map[string]bool, error) {
	rows, err := taListRows(ctx)
	if err != nil {
		return nil, err
	}
	supis := make(map[string]bool)
	for _, r := range taRowsForTenant(rows, false, tenantId) {
		supis[r.UeId] = true
	}
	return supis, nil
}

// TaSupiByGPSI returns the SUPI of the subscriber with this GPSI (the TA's GPSI index).
// The error wraps provision.ErrNotFound if there is none.
func TaSupiByGPSI(ctx context.Context, gpsi string) (string, error) {
	p, err := trustAnchor()
	if err != nil {
		return "", err
	}
	s, err := p.LookupGPSI(ctx, gpsi)
	if err != nil {
		return "", err
	}
	return s.SUPI, nil
}

// TaSmDataOfOthers returns the session management data of all subscribers except supi,
// all PLMNs (the static IP check compares against them). It reads every subscriber; one
// with unreadable data is left out, so its static IPs are not compared.
func TaSmDataOfOthers(ctx context.Context, supi string) ([]models.SessionManagementSubscriptionData, error) {
	p, err := trustAnchor()
	if err != nil {
		return nil, err
	}
	subs, err := p.List(ctx)
	if err != nil {
		return nil, err
	}
	var out []models.SessionManagementSubscriptionData
	for _, s := range subs {
		if s.SUPI == supi {
			continue
		}
		sms, serr := taSmDataOf(ctx, s)
		if taUnreadable(serr) {
			logger.ProcLog.Warnf("[TA] static IP check without owner %d: %v", s.Owner, serr)
			continue
		}
		if serr != nil {
			return nil, serr
		}
		out = append(out, sms...)
	}
	return out, nil
}

// taSmDataOf returns the session management data of one subscriber, all PLMNs.
func taSmDataOf(ctx context.Context, s provision.Subscriber) ([]models.SessionManagementSubscriptionData, error) {
	amByPlmn, err := s.Each(ctx, taAmDataColl) // the subscriber's PLMNs
	if err != nil {
		return nil, err
	}
	var out []models.SessionManagementSubscriptionData
	for plmn := range amByPlmn {
		items, ierr := s.Items(ctx, taSmDataColl, schema.Params{paramServingPlmn: plmn})
		if ierr != nil {
			return nil, ierr
		}
		for _, b := range items {
			var sm models.SessionManagementSubscriptionData
			if uerr := json.Unmarshal(b, &sm); uerr != nil {
				return nil, fmt.Errorf("%w: smData (owner %d): %w", errTaRecord, s.Owner, uerr)
			}
			out = append(out, sm)
		}
	}
	return out, nil
}

// TaChargingDocs returns the provisioned charging data of all subscribers with the
// given charging method, in the document shape the charging page got from MongoDB. A
// subscriber with unreadable data is left out.
func TaChargingDocs(ctx context.Context, method string) ([]policydata.Doc, error) {
	p, err := trustAnchor()
	if err != nil {
		return nil, err
	}
	subs, err := p.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]policydata.Doc, 0)
	for _, s := range subs {
		lists, eerr := s.Each(ctx, taChargingColl)
		if taUnreadable(eerr) {
			logger.ProcLog.Warnf("[TA] charging list without owner %d: %v", s.Owner, eerr)
			continue
		}
		if eerr != nil {
			return nil, eerr
		}
		for _, plmn := range sortedKeys(lists) {
			docs, derr := policydata.Docs(policydata.Charging, s.SUPI, plmn, lists[plmn])
			if derr != nil { // the stored list is no list of charging data: only this subscriber's problem
				logger.ProcLog.Warnf("[TA] charging list without owner %d, PLMN %s: %v", s.Owner, plmn, derr)
				continue
			}
			out = append(out, policydata.Match(docs, map[string]string{"chargingMethod": method})...)
		}
	}
	return out, nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// taErrorResponse answers a request whose TA step failed. It returns the HTTP status.
// The answer and the log carry no SUPI and no internal error text (owner IDs, gRPC
// details); the 409 text repeats only the ueId the client sent.
func taErrorResponse(c *gin.Context, ueId string, err error) int {
	status, cause := http.StatusInternalServerError, "trust anchor error"
	switch {
	case errors.Is(err, provision.ErrExists):
		status, cause = http.StatusConflict, ueId+" already exists"
	case errors.Is(err, provision.ErrGPSITaken):
		status, cause = http.StatusBadRequest, "duplicate gpsi" // as the MongoDB check answered
	case errors.Is(err, errTaInput), errors.Is(err, provision.ErrBadData):
		status, cause = http.StatusBadRequest, err.Error() // input errors name fields, not identifiers
	case errors.Is(err, ErrTaNotConnected):
		status, cause = http.StatusServiceUnavailable, "trust anchor not connected"
	}
	logger.ProcLog.Errorf("[TA] %s: %d: %v", c.FullPath(), status, err)
	c.JSON(status, gin.H{"cause": cause})
	return status
}
