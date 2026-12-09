package tools

import (
	"github.com/maescalantehe/datadis-mcp/datadis"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type getGroupsInput struct{}

// RegisterGetGroups adds get_groups.
func RegisterGetGroups(server *mcp.Server, client *datadis.Client) {
	addTool[getGroupsInput](server, client, &mcp.Tool{
		Name: "get_groups",
		Description: "Lists the user groups the account belongs to, such as energy communities, with their name and description. " +
			"Personal accounts may get 403 from Datadis here: the endpoint needs a permission they lack.",
	}, "get-groups-v2")
}
