package WebUI

// MongoDB reads of subscriber data that only the migration (ta_migrate.go) still needs.
// Decisions D37: the handlers read the trust anchor only.

import (
	"encoding/json"

	"go.mongodb.org/mongo-driver/bson"

	"github.com/free5gc/openapi/models"
	"github.com/free5gc/util/mongoapi"
)

// mongoSubsData reads one subscriber in one PLMN from MongoDB, as GetSubscriberByID did
// before decisions D37. Only the migration (ta_migrate.go) uses it now.
func mongoSubsData(ueId, servingPlmnId string) (*SubsData, error) {
	filterUeIdOnly := bson.M{"ueId": ueId}
	filter := bson.M{"ueId": ueId, "servingPlmnId": servingPlmnId}

	authSubsDataInterface, err := mongoapi.RestfulAPIGetOne(authWebSubsDataColl, filterUeIdOnly)
	if err != nil {
		return nil, err
	}
	amDataDataInterface, err := mongoapi.RestfulAPIGetOne(amDataColl, filter)
	if err != nil {
		return nil, err
	}
	smDataDataInterface, err := mongoapi.RestfulAPIGetMany(smDataColl, filter)
	if err != nil {
		return nil, err
	}
	smfSelDataInterface, err := mongoapi.RestfulAPIGetOne(smfSelDataColl, filter)
	if err != nil {
		return nil, err
	}
	amPolicyDataInterface, err := mongoapi.RestfulAPIGetOne(amPolicyDataColl, filterUeIdOnly)
	if err != nil {
		return nil, err
	}
	smPolicyDataInterface, err := mongoapi.RestfulAPIGetOne(smPolicyDataColl, filterUeIdOnly)
	if err != nil {
		return nil, err
	}
	flowRuleDataInterface, err := mongoapi.RestfulAPIGetMany(flowRuleDataColl, filter)
	if err != nil {
		return nil, err
	}
	qosFlowInterface, err := mongoapi.RestfulAPIGetMany(qosFlowDataColl, filter)
	if err != nil {
		return nil, err
	}
	// PCF stores a per-session copy of each charging document here, with a ratingGroup
	// (decisions D36). Only the provisioned documents (no ratingGroup) belong to the subscriber.
	provisioned := bson.M{"ueId": ueId, "servingPlmnId": servingPlmnId, "ratingGroup": bson.M{"$exists": false}}
	chargingDatasInterface, err := mongoapi.RestfulAPIGetMany(chargingDataColl, provisioned)
	if err != nil {
		return nil, err
	}

	var authSubsData WebAuthenticationSubscription
	if err = json.Unmarshal(mapToByte(authSubsDataInterface), &authSubsData); err != nil {
		return nil, err
	}
	var amDataData models.AccessAndMobilitySubscriptionData
	if err = json.Unmarshal(mapToByte(amDataDataInterface), &amDataData); err != nil {
		return nil, err
	}
	var smDataData []models.SessionManagementSubscriptionData
	if err = json.Unmarshal(sliceToByte(smDataDataInterface), &smDataData); err != nil {
		return nil, err
	}
	var smfSelData models.SmfSelectionSubscriptionData
	if err = json.Unmarshal(mapToByte(smfSelDataInterface), &smfSelData); err != nil {
		return nil, err
	}
	var amPolicyData models.AmPolicyData
	if err = json.Unmarshal(mapToByte(amPolicyDataInterface), &amPolicyData); err != nil {
		return nil, err
	}
	var smPolicyData models.SmPolicyData
	if err = json.Unmarshal(mapToByte(smPolicyDataInterface), &smPolicyData); err != nil {
		return nil, err
	}
	var flowRules []FlowRule
	if err = json.Unmarshal(sliceToByte(flowRuleDataInterface), &flowRules); err != nil {
		return nil, err
	}
	var qosFlows []QosFlow
	if err = json.Unmarshal(sliceToByte(qosFlowInterface), &qosFlows); err != nil {
		return nil, err
	}
	var chargingDatas []ChargingData
	if err = json.Unmarshal(sliceToByte(chargingDatasInterface), &chargingDatas); err != nil {
		return nil, err
	}

	if flowRules == nil {
		flowRules = make([]FlowRule, 0)
	}
	if qosFlows == nil {
		qosFlows = make([]QosFlow, 0)
	}
	if chargingDatas == nil {
		chargingDatas = make([]ChargingData, 0)
	}

	for key, SnssaiData := range smPolicyData.SmPolicySnssaiData {
		tmpSmPolicyDnnData := make(map[string]models.SmPolicyDnnData)
		for escapedDnn, dnn := range SnssaiData.SmPolicyDnnData {
			dnnKey := UnescapeDnn(escapedDnn)
			tmpSmPolicyDnnData[dnnKey] = dnn
		}
		SnssaiData.SmPolicyDnnData = tmpSmPolicyDnnData
		smPolicyData.SmPolicySnssaiData[key] = SnssaiData
	}

	return &SubsData{
		PlmnID:                            servingPlmnId,
		UeId:                              ueId,
		WebAuthenticationSubscription:     authSubsData,
		AccessAndMobilitySubscriptionData: amDataData,
		SessionManagementSubscriptionData: smDataData,
		SmfSelectionSubscriptionData:      smfSelData,
		AmPolicyData:                      amPolicyData,
		SmPolicyData:                      smPolicyData,
		FlowRules:                         flowRules,
		QosFlows:                          qosFlows,
		ChargingDatas:                     chargingDatas,
	}, nil
}
