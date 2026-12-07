package mcpserver

import (
	"context"
	"fmt"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"ntdsk.com/oracle/internal/oci"
)

const (
	DEFAULT_LIMIT  = 50
	MAX_LIMIT      = 100
	RESOURCES      = "instances, images, shapes, vcns, subnets, security_lists, nsgs, route_tables, internet_gateways, nat_gateways, service_gateways"
	READ_RESOURCES = "instances, vcns, subnets, security_lists, nsgs, route_tables, internet_gateways, nat_gateways, service_gateways"
	OPERATIONS     = "start, stop, softstop, reset, softreset"
	ACT_ACTIONS    = "network_create, vcn_update, vcn_delete, subnet_update, subnet_delete, security_list_update, route_table_update, nsg_rule_add, nsg_rule_remove, gateway_update, gateway_delete, dhcp_update, start, stop, softstop, reset, softreset"
)

type Server struct {
	client  *oci.Client
	timeout time.Duration
}

func New(client *oci.Client) *Server {
	return &Server{client: client, timeout: client.Timeout()}
}

func (s *Server) Register(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "oci_doc",
		Description: "Documentation for this OCI server: every tool, action and data field, with examples. Call it first to learn what is available. Read-only and needs no credentials.",
	}, s.doc)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "oci_search",
		Description: fmt.Sprintf("List OCI compute and network resources. Actions: %s. Filters go in 'data'. Read-only.", RESOURCES),
	}, s.search)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "oci_read",
		Description: fmt.Sprintf("Read one OCI resource by OCID, including security rules, routes and VNIC IPs. Actions: %s. Read-only.", READ_RESOURCES),
	}, s.read)

	if actAllowed() {
		mcp.AddTool(server, &mcp.Tool{
			Name:        "oci_act",
			Description: fmt.Sprintf("Power actions on an instance, or create a full VCN network (vcn, internet gateway, route table, security list, subnet). Actions: %s. Requires 'confirm' in 'data'.", ACT_ACTIONS),
		}, s.act)
	}
}

func (s *Server) withTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, s.timeout)
}

func textResult(text string) (*mcp.CallToolResult, any, error) {
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: text}},
	}, nil, nil
}

func paged(body string, next *string, count int) (*mcp.CallToolResult, any, error) {
	out := fmt.Sprintf("%s\nTotal: %d", body, count)
	if next != nil {
		out = fmt.Sprintf("%s\nnext_page: %s", out, *next)
	}
	return textResult(out)
}
