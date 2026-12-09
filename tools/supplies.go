package tools

import (
	"github.com/maescalantehe/datadis-mcp/datadis"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type getSuppliesInput struct {
	authorized
	DistributorCode distributorCode `json:"distributorCode,omitempty" jsonschema:"Only list the supplies of this distributor, using a code from get_distributors_with_supplies."`
}

// RegisterGetSupplies adds get_supplies.
func RegisterGetSupplies(server *mcp.Server, client *datadis.Client) {
	addTool[getSuppliesInput](server, client, &mcp.Tool{
		Name: "get_supplies",
		Description: "Lists the electricity supplies of the account, or of a person who authorized it. " +
			"Each supply gives its CUPS, address, contract dates, distributorCode and pointType, which the other tools ask for." +
			noteDistributorError,
	}, "get-supplies-v2")
}
