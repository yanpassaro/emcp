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
			Description: fmt.Sprintf("Power actions on an OCI instance. Actions: %s. Requires 'confirm' in 'data'.", OPERATIONS),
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
