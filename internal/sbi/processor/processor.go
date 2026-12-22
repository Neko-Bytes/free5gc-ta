package processor

import (
	"github.com/gin-gonic/gin"

	"github.com/free5gc/udr/internal/database"
	"github.com/free5gc/udr/pkg/app"
	"github.com/free5gc/util/metrics/sbi"
)

type Processor struct {
	app.App
	database.DbConnector
}

func NewProcessor(udr app.App) *Processor {
	return &Processor{
		App:         udr,
		DbConnector: database.NewDbConnector(udr.Config().Configuration.DbConnectorType),
	}
}

// respondDBError answers a request whose DbConnector call failed (database.ProblemFor).
func respondDBError(c *gin.Context, err error) {
	pd := database.ProblemFor(err)
	c.Set(sbi.IN_PB_DETAILS_CTX_STR, pd.Cause)
	c.JSON(int(pd.Status), pd)
}
