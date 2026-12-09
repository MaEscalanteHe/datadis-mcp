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
		// The docs give maxPower both in kW and in W; real values are kW
		// (checked against a 5 kW contract on 2026-12-09).
		Description: "Returns the highest power demanded by one supply, in kW, in each tariff period of a range of months, " +
			"with the date and time it happened." +
			noteRangeLimits + noteDistributorError,
	}, "get-max-power-v2")
}
