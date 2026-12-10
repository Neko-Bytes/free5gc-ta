package database

import (
	"go.mongodb.org/mongo-driver/bson"

	"github.com/free5gc/openapi/models"
	"github.com/free5gc/udr/internal/database/mongodb"
	"github.com/free5gc/udr/internal/database/tasdkdb"
	"github.com/free5gc/udr/internal/logger"
	"github.com/free5gc/udr/pkg/factory"
)

const (
	APPDATA_INFLUDATA_DB_COLLECTION_NAME       = "applicationData.influenceData"
	APPDATA_INFLUDATA_SUBSC_DB_COLLECTION_NAME = "applicationData.influenceData.subsToNotify"
	APPDATA_PFD_DB_COLLECTION_NAME             = "applicationData.pfds"

	DBCONNECTOR_TYPE_MONGODB factory.DbType = "mongodb"
	// The trust anchor (shared tasdk module, docs/ta-integration/). "trust-anchor-sdk" is an
	// alias. The connector is connected in UdrApp.Start before it serves requests.
	DBCONNECTOR_TYPE_TRUSTANCHOR     = factory.DbTypeTrustAnchor
	DBCONNECTOR_TYPE_TRUSTANCHOR_SDK = factory.DbTypeTrustAnchorSDK
)

type DbConnector interface {
	PatchDataToDBAndNotify(collName string, ueId string, patchItem []models.PatchItem, filter bson.M) (
		map[string]interface{}, map[string]interface{}, error)
	GetDataFromDB(collName string, filter bson.M) (map[string]interface{}, *models.ProblemDetails)
	GetDataFromDBWithArg(collName string, filter bson.M, strength int) (map[string]interface{}, *models.ProblemDetails)
	DeleteDataFromDB(collName string, filter bson.M)
	PutDataToDB(collName string, filter bson.M, data map[string]interface{}) (bool, error)
	GetManyFromDB(collName string, filter bson.M) ([]map[string]interface{}, error)
	// GetManyFromDBWithArg is GetManyFromDB with a collation strength
	// (mongoapi.COLLATION_STRENGTH_*), as upstream passes to mongoapi.RestfulAPIGetMany.
	GetManyFromDBWithArg(collName string, filter bson.M, strength int) ([]map[string]interface{}, error)
	// MergePatchDataToDB applies a JSON merge patch (RFC 7396), like mongoapi.RestfulAPIMergePatch.
	MergePatchDataToDB(collName string, filter bson.M, patch map[string]interface{}) error
	// JSONPatchExtendDataToDB applies a JSON Patch (RFC 6902) to the field dataName of one
	// record, like mongoapi.RestfulAPIJSONPatchExtend.
	JSONPatchExtendDataToDB(collName string, filter bson.M, patchJSON []byte, dataName string) error
	// DeleteOneFromDB is DeleteDataFromDB with an error result, like mongoapi.RestfulAPIDeleteOne.
	DeleteOneFromDB(collName string, filter bson.M) error
	DeleteOwnerFromDB(ueId string) error
}

// Compile-time check: the build fails here if tasdkdb.Connector stops matching DbConnector.
var _ DbConnector = (*tasdkdb.Connector)(nil)

func NewDbConnector(dbName factory.DbType) DbConnector {
	switch dbName {
	case DBCONNECTOR_TYPE_MONGODB:
		return mongodb.NewMongoDbConnector(factory.UdrConfig.Configuration.Mongodb)
	case DBCONNECTOR_TYPE_TRUSTANCHOR, DBCONNECTOR_TYPE_TRUSTANCHOR_SDK:
		return tasdkdb.New()
	default:
		logger.DbLog.Fatalf("Unsupported database type: %s", dbName)
		return nil
	}
}
