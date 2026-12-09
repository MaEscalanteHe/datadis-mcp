package tools

import (
	"github.com/maescalantehe/datadis-mcp/datadis"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type getConsumptionDataInput struct {
	supply
	monthRange
	MeasurementType measurementType `json:"measurementType" jsonschema:"\"0\" for hourly values, \"1\" for quarter-hourly values."`
	PointType       string          `json:"pointType" jsonschema:"Point type of the supply (1 to 5), as returned by get_supplies."`
	authorized
}

// RegisterGetConsumptionData adds get_consumption_data.
func RegisterGetConsumptionData(server *mcp.Server, client *datadis.Client) {
	addTool[getConsumptionDataInput](server, client, &mcp.Tool{
		Name: "get_consumption_data",
		Description: "Returns the load curve of one supply for a range of months: consumed kWh per hour or per quarter hour, " +
			"whether each value is real or estimated, and the surplus, generation and self-consumption kWh. " +
			"Quarter-hourly values exist only for pointType 1 and 2, and also 3 with E-distribución (distributorCode 2). " +
			"Keep ranges short: one month of quarter-hourly values is about 2,900 rows." +
			noteRangeLimits + noteDistributorError,
	}, "get-consumption-data-v2")
}
