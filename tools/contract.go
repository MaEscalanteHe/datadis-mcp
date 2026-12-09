package tools

import (
	"github.com/maescalantehe/datadis-mcp/datadis"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type getContractDetailInput struct {
	supply
	authorized
}

// RegisterGetContractDetail adds get_contract_detail.
func RegisterGetContractDetail(server *mcp.Server, client *datadis.Client) {
	addTool[getContractDetailInput](server, client, &mcp.Tool{
		Name: "get_contract_detail",
		Description: "Returns the contracts of one supply: access tariff, contracted power per period in kW, power control mode, " +
			"start and end dates and, when there is one, the self-consumption setup. The retailer only appears for the supply's owner." +
			noteDistributorError,
	}, "get-contract-detail-v2")
}
