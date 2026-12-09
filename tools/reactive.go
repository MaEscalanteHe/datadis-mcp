package tools

import (
	"github.com/maescalantehe/datadis-mcp/datadis"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type getReactiveDataInput struct {
	supply
	monthRange
	authorized
}

// RegisterGetReactiveData adds get_reactive_data.
func RegisterGetReactiveData(server *mcp.Server, client *datadis.Client) {
	addTool[getReactiveDataInput](server, client, &mcp.Tool{
		Name: "get_reactive_data",
		Description: "Returns the reactive energy of one supply per month and tariff period (energy_p1 to energy_p6) for a range of months. " +
			"When there is none, energy is null and reactiveEnergy.code explains why, such as 8 (\"No existen datos en el periodo solicitado\")." +
			noteRangeLimits + noteDistributorError,
	}, "get-reactive-data-v2")
}
