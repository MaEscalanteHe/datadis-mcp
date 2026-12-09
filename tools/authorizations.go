package tools

import (
	"github.com/maescalantehe/datadis-mcp/datadis"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type listAuthorizationsInput struct {
	OwnerNif string `json:"ownerNif,omitempty" jsonschema:"Only list the authorizations over supplies owned by this NIF."`
}

// RegisterListAuthorizations adds list_authorizations.
func RegisterListAuthorizations(server *mcp.Server, client *datadis.Client) {
	addTool[listAuthorizationsInput](server, client, &mcp.Tool{
		Name: "list_authorizations",
		Description: "Lists the data access authorizations of the account: owner and authorized NIF, CUPS, status and validity dates. " +
			"Read-only: authorizations cannot be created or cancelled through this server. " +
			"Personal accounts may get 403 from Datadis here: the endpoint needs a permission they lack.",
	}, "list-authorization")
}
