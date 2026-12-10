package schema

// fixed returns a key rule for a key without parameters.
func fixed(key string) []KeyRule { return []KeyRule{{Prefix: key}} }

// by returns a key rule "prefix + value of param".
func by(param, prefix string) []KeyRule { return []KeyRule{{Param: param, Prefix: prefix}} }

// table is schema version 1.
//
// Compatibility with the code before tasdk (NFs/udr/internal/database/tadb buildKey,
// webconsole/backend/WebUI/ta_subscriber.go):
//   - "same": same key as today, so existing data stays readable.
//   - "fixed": today's key was wrong (records collided or never matched). Only UDR writes
//     these, at runtime, so old values are simply not found again.
//
// To change a key later: edit it here, add a schema test, and plan a migration if the
// old key holds provisioned data.
var table = []Resource{
	// --- Subscription data: subscriber owner, category 3 -------------------------------
	{Coll: "subscriptionData.authenticationData.authenticationSubscription", Type: "authSubs",
		Owner: OwnerSubscriber, Category: CatSubscriptionData, Keys: fixed("auth")}, // same (webconsole writes it)
	{Coll: "subscriptionData.authenticationData.authenticationStatus", Type: "authStatus",
		Owner: OwnerSubscriber, Category: CatSubscriptionData, Keys: fixed("authStatus")}, // same
	{Coll: "subscriptionData.ueUpdateConfirmationData.sorData", Type: "sorData",
		Owner: OwnerSubscriber, Category: CatSubscriptionData, Keys: fixed("sorData")}, // same
	{Coll: "subscriptionData.provisionedData.amData", Type: "amData",
		Owner: OwnerSubscriber, Category: CatSubscriptionData, Keys: by("servingPlmnId", "amData_")}, // same
	{Coll: "subscriptionData.provisionedData.smfSelectionSubscriptionData", Type: "smfSelData",
		Owner: OwnerSubscriber, Category: CatSubscriptionData, Keys: by("servingPlmnId", "smfSelData_")}, // same
	// The webconsole writes one item per network slice: "smData_<plmn>/<slice>" (ItemKey).
	// The old single record "smData_<plmn>" (first slice only) is still found by the list.
	{Coll: "subscriptionData.provisionedData.smData", Type: "smData",
		Owner: OwnerSubscriber, Category: CatSubscriptionData, Keys: by("servingPlmnId", "smData_"),
		List: &KeyRule{Param: "servingPlmnId", Prefix: "smData_"}}, // same key; list fixed (was: whole category)
	{Coll: "subscriptionData.provisionedData.smsData", Type: "smsData",
		Owner: OwnerSubscriber, Category: CatSubscriptionData, Keys: by("servingPlmnId", "smsData_")}, // fixed
	{Coll: "subscriptionData.provisionedData.smsMngData", Type: "smsMngData",
		Owner: OwnerSubscriber, Category: CatSubscriptionData, Keys: by("servingPlmnId", "smsMngData_")}, // fixed
	{Coll: "subscriptionData.provisionedData.traceData", Type: "traceData",
		Owner: OwnerSubscriber, Category: CatSubscriptionData, Keys: by("servingPlmnId", "traceData_")}, // fixed
	{Coll: "subscriptionData.contextData.amf3gppAccess", Type: "amf3gppAccess",
		Owner: OwnerSubscriber, Category: CatSubscriptionData, Keys: fixed("context_amf3gpp")}, // fixed (old case never matched)
	{Coll: "subscriptionData.contextData.amfNon3gppAccess", Type: "amfNon3gppAccess",
		Owner: OwnerSubscriber, Category: CatSubscriptionData, Keys: fixed("context_amfNon3gpp")}, // fixed
	{Coll: "subscriptionData.contextData.smfRegistrations", Type: "smfRegistration",
		Owner: OwnerSubscriber, Category: CatSubscriptionData, Keys: by("pduSessionId", "context_smf_"),
		List: &KeyRule{Prefix: "context_smf_"}}, // same key; list fixed
	{Coll: "subscriptionData.contextData.smsf3gppAccess", Type: "smsf3gppAccess",
		Owner: OwnerSubscriber, Category: CatSubscriptionData, Keys: fixed("context_smsf3gpp")}, // same
	{Coll: "subscriptionData.contextData.smsfNon3gppAccess", Type: "smsfNon3gppAccess",
		Owner: OwnerSubscriber, Category: CatSubscriptionData, Keys: fixed("context_smsfNon3gpp")}, // same
	{Coll: "subscriptionData.eeProfileData", Type: "eeProfileData",
		Owner: OwnerSubscriber, Category: CatSubscriptionData, Keys: fixed("eeProfileData")}, // fixed (was the full collName)
	{Coll: "subscriptionData.identityData", Type: "identityData",
		Owner: OwnerSubscriber, Category: CatSubscriptionData, Keys: fixed("identityData")}, // fixed; adapter must take ueId from the $or filter
	{Coll: "subscriptionData.operatorDeterminedBarringData", Type: "odbData",
		Owner: OwnerSubscriber, Category: CatSubscriptionData, Keys: fixed("odbData")}, // fixed
	{Coll: "subscriptionData.operatorSpecificData", Type: "operatorSpecificData",
		Owner: OwnerSubscriber, Category: CatSubscriptionData, Keys: fixed("operatorSpecificData")}, // fixed
	{Coll: "subscriptionData.ppData", Type: "ppData",
		Owner: OwnerSubscriber, Category: CatSubscriptionData, Keys: fixed("ppData")}, // fixed

	// Shared data is not per subscriber: core owner.
	{Coll: "subscriptionData.sharedData", Type: "sharedData",
		Owner: OwnerCore, Category: CatSubscriptionData, Keys: by("sharedDataId", "sharedData_")}, // fixed (all ids collided)

	// --- Policy data: category 4 ---------------------------------------------------------
	{Coll: "policyData.ues.amData", Type: "amPolicy",
		Owner: OwnerSubscriber, Category: CatPolicyData, Keys: fixed("amPolicy")}, // same (webconsole writes it)
	// PolicyDataUesUeIdSmDataPatchProcedure writes usage-monitoring data into this
	// collection with a "limitId" filter (processor/default.go:383). Kept as today.
	{Coll: "policyData.ues.smData", Type: "smPolicy",
		Owner: OwnerSubscriber, Category: CatPolicyData,
		Keys: []KeyRule{{Param: "limitId", Prefix: "limit_"}, {Prefix: "smPolicy"}}}, // same
	{Coll: "policyData.ues.smData.usageMonData", Type: "usageMonData",
		Owner: OwnerSubscriber, Category: CatPolicyData, Keys: by("usageMonId", "usageMon_"),
		List: &KeyRule{Prefix: "usageMon_"}}, // same key; list fixed
	{Coll: "policyData.ues.uePolicySet", Type: "uePolicySet",
		Owner: OwnerSubscriber, Category: CatPolicyData, Keys: fixed("uePolicySet")}, // fixed
	{Coll: "policyData.ues.operatorSpecificData", Type: "policyOperatorSpecificData",
		Owner: OwnerSubscriber, Category: CatPolicyData, Keys: fixed("operatorSpecificData")}, // fixed
	{Coll: "policyData.plmns.uePolicySet", Type: "plmnUePolicySet",
		Owner: OwnerCore, Category: CatPolicyData, Keys: by("plmnId", "plmnUePolicySet_")}, // fixed (all PLMNs collided)
	{Coll: "policyData.sponsorConnectivityData", Type: "sponsorConnectivityData",
		Owner: OwnerCore, Category: CatPolicyData, Keys: by("sponsorId", "sponsorConnectivity_")}, // fixed (all sponsors collided)
	{Coll: "policyData.bdtData", Type: "bdtData",
		Owner: OwnerCore, Category: CatPolicyData, Keys: by("bdtReferenceId", "bdtData_"),
		List: &KeyRule{Prefix: "bdtData_"}}, // fixed (list returned other policy records too)

	// --- Webconsole only: data that only the webconsole UI reads back -----------------------
	// The UDR never asks for these. PCF reads flow rules, QoS flows and charging data
	// (decisions D36); CHF reads only PCF's per-session copies in MongoDB.
	// Before tasdk these keys were in category 0, where the core has no link (TA guide step 4).
	{Coll: "subscriptionData.authenticationData.webAuthenticationSubscription", Type: "webAuth",
		Owner: OwnerSubscriber, Category: CatSubscriptionData, Keys: fixed("webAuth")}, // moved from cat 0
	{Coll: "policyData.ues.flowRule", Type: "flowRules", // value: the UI's list of flow rules
		Owner: OwnerSubscriber, Category: CatPolicyData, Keys: by("servingPlmnId", "flowRules_")}, // moved from cat 0
	{Coll: "policyData.ues.qosFlow", Type: "qosFlows", // value: the UI's list of QoS flows
		Owner: OwnerSubscriber, Category: CatPolicyData, Keys: by("servingPlmnId", "qosFlows_")}, // moved from cat 0
	{Coll: "policyData.ues.chargingData", Type: "chargingDatas", // value: the UI's list of charging data
		Owner: OwnerSubscriber, Category: CatPolicyData, Keys: by("servingPlmnId", "chargingDatas_")}, // moved from cat 0
	{Coll: "webconsole.tenant", Type: "tenant", // value: {"tenantId": "..."}; decisions D35
		Owner: OwnerSubscriber, Category: CatSubscriptionData, Keys: fixed("tenant")}, // new

	// --- Application data: core owner, own categories --------------------------------------
	{Coll: "applicationData.influenceData", Type: "influenceData",
		Owner: OwnerCore, Category: CatInfluenceData, Keys: by("influenceId", ""),
		List: &KeyRule{}}, // same (category 1 holds only influence data)
	{Coll: "applicationData.pfds", Type: "pfdData",
		Owner: OwnerCore, Category: CatPfd, Keys: by("applicationId", ""),
		List: &KeyRule{}}, // same (category 2 holds only PFDs)
}
