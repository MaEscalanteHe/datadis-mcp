package tools

import (
	"github.com/maescalantehe/datadis-mcp/datadis"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type getMaxPowerInput struct {
	supply
	monthRange
	authorized
}

// RegisterGetMaxPower adds get_max_power.
func RegisterGetMaxPower(server *mcp.Server, client *datadis.Client) {
	addTool[getMaxPowerInput](server, client, &mcp.Tool{
		Name: "get_max_power",
		Description: "Returns the highest power demanded by one supply in each tariff period of a range of months, " +
			"with the date and time it happened. Datadis's documentation gives the unit of maxPower both as kW and as W." +
			noteRangeLimits + noteDistributorError,
	}, "get-max-power-v2")
}
