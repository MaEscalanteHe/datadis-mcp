package tools

import (
	"github.com/maescalantehe/datadis-mcp/datadis"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type getDistributorsWithSuppliesInput struct {
	authorized
}

// RegisterGetDistributorsWithSupplies adds get_distributors_with_supplies.
func RegisterGetDistributorsWithSupplies(server *mcp.Server, client *datadis.Client) {
	addTool[getDistributorsWithSuppliesInput](server, client, &mcp.Tool{
		Name: "get_distributors_with_supplies",
		Description: "Lists the codes of the distributors where the account, or a person who authorized it, has supplies. " +
			distributorCodes + noteDistributorError,
	}, "get-distributors-with-supplies-v2")
}
