package database

import (
	"go.mongodb.org/mongo-driver/bson"

	"github.com/free5gc/openapi/models"
	"github.com/free5gc/udr/internal/database/mongodb"
	"github.com/free5gc/udr/internal/database/tadb"
	"github.com/free5gc/udr/internal/database/tasdkdb"
	"github.com/free5gc/udr/internal/logger"
	"github.com/free5gc/udr/pkg/factory"
)

const (
	APPDATA_INFLUDATA_DB_COLLECTION_NAME       = "applicationData.influenceData"
	APPDATA_INFLUDATA_SUBSC_DB_COLLECTION_NAME = "applicationData.influenceData.subsToNotify"
	APPDATA_PFD_DB_COLLECTION_NAME             = "applicationData.pfds"

	DBCONNECTOR_TYPE_MONGODB     factory.DbType = "mongodb"
	DBCONNECTOR_TYPE_TRUSTANCHOR factory.DbType = "trust-anchor"
	// DBCONNECTOR_TYPE_TRUSTANCHOR_SDK uses the shared tasdk module (docs/ta-integration/PLAN.md phase 5).
	// The connector must be connected in UdrApp.Start before it serves requests.
	DBCONNECTOR_TYPE_TRUSTANCHOR_SDK factory.DbType = "trust-anchor-sdk"
)

type DbConnector interface {
	PatchDataToDBAndNotify(collName string, ueId string, patchItem []models.PatchItem, filter bson.M) (
		map[string]interface{}, map[string]interface{}, error)
	GetDataFromDB(collName string, filter bson.M) (map[string]interface{}, *models.ProblemDetails)
	GetDataFromDBWithArg(collName string, filter bson.M, strength int) (map[string]interface{}, *models.ProblemDetails)
	DeleteDataFromDB(collName string, filter bson.M)
	PutDataToDB(collName string, filter bson.M, data map[string]interface{}) (bool, error)
	GetManyFromDB(collName string, filter bson.M) ([]map[string]interface{}, error)
	DeleteOwnerFromDB(ueId string) error
}

// Compile-time check: the build fails here if tasdkdb.Connector stops matching DbConnector.
var _ DbConnector = (*tasdkdb.Connector)(nil)

func NewDbConnector(dbName factory.DbType) DbConnector {
	if dbName == DBCONNECTOR_TYPE_MONGODB {
		return mongodb.NewMongoDbConnector(factory.UdrConfig.Configuration.Mongodb)
	} else if dbName == DBCONNECTOR_TYPE_TRUSTANCHOR {
		return tadb.NewTaDbConnector()
	} else if dbName == DBCONNECTOR_TYPE_TRUSTANCHOR_SDK {
		return tasdkdb.New()
	} else {
		logger.DbLog.Fatalf("Unsupported database type: %s", dbName)
		return nil
	}
}
