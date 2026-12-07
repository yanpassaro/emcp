package mcpserver

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/oracle/oci-go-sdk/v65/core"
)

type searchInput struct {
	Action string     `json:"action" jsonschema:"instances, images, shapes, vcns, subnets, security_lists, nsgs, route_tables, internet_gateways, nat_gateways or service_gateways (required)."`
	Data   searchData `json:"data,omitempty" jsonschema:"Filters for the chosen action; fields that do not apply are ignored."`
}

type searchData struct {
	CompartmentID      string `json:"compartment_id,omitempty" jsonschema:"Compartment OCID (default: OCI_COMPARTMENT_ID)."`
	VcnID              string `json:"vcn_id,omitempty" jsonschema:"VCN OCID to filter network resources."`
	DisplayName        string `json:"display_name,omitempty" jsonschema:"Exact display name filter."`
	LifecycleState     string `json:"lifecycle_state,omitempty" jsonschema:"Lifecycle state filter, e.g. RUNNING, STOPPED, AVAILABLE."`
	AvailabilityDomain string `json:"availability_domain,omitempty" jsonschema:"Availability domain (required for shapes)."`
	Limit              *int   `json:"limit,omitempty" jsonschema:"Items per page (1-100, default 50)."`
	Page               string `json:"page,omitempty" jsonschema:"opc-next-page token from the previous call."`
}

type query struct {
	compartment string
	vcn         string
	name        string
	state       string
	ad          string
	limit       int
	page        *string
}

func (s *Server) search(ctx context.Context, _ *mcp.CallToolRequest, in searchInput) (*mcp.CallToolResult, any, error) {
	action := strings.ToLower(strings.TrimSpace(in.Action))
	if action == "" {
		return nil, nil, errors.New("'action' é obrigatório")
	}

	q, err := s.newQuery(in.Data)
	if err != nil {
		return nil, nil, err
	}

	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

	switch action {
	case "instances":
		return s.searchInstances(ctx, q)
	case "images":
		return s.searchImages(ctx, q)
	case "shapes":
		return s.searchShapes(ctx, q)
	case "vcns":
		return s.searchVcns(ctx, q)
	case "subnets":
		return s.searchSubnets(ctx, q)
	case "security_lists":
		return s.searchSecurityLists(ctx, q)
	case "nsgs":
		return s.searchNsgs(ctx, q)
	case "route_tables":
		return s.searchRouteTables(ctx, q)
	case "internet_gateways":
		return s.searchInternetGateways(ctx, q)
	case "nat_gateways":
		return s.searchNatGateways(ctx, q)
	case "service_gateways":
		return s.searchServiceGateways(ctx, q)
	}

	return nil, nil, fmt.Errorf("'action' inválido: %s", RESOURCES)
}

func (s *Server) newQuery(data searchData) (query, error) {
	compartment := cmp.Or(strings.TrimSpace(data.CompartmentID), s.client.CompartmentID())
	if compartment == "" {
		return query{}, errors.New("'compartment_id' é obrigatório (ou defina OCI_COMPARTMENT_ID)")
	}

	limit := DEFAULT_LIMIT
	if data.Limit != nil {
		if *data.Limit > 0 {
			limit = *data.Limit
		}
	}

	if limit > MAX_LIMIT {
		limit = MAX_LIMIT
	}

	q := query{
		compartment: compartment,
		vcn:         strings.TrimSpace(data.VcnID),
		name:        strings.TrimSpace(data.DisplayName),
		state:       strings.ToUpper(strings.TrimSpace(data.LifecycleState)),
		ad:          strings.TrimSpace(data.AvailabilityDomain),
		limit:       limit,
	}

	page := strings.TrimSpace(data.Page)
	if page != "" {
		q.page = &page
	}

	return q, nil
}

func (s *Server) searchInstances(ctx context.Context, q query) (*mcp.CallToolResult, any, error) {
	resp, err := s.client.Compute.ListInstances(ctx, core.ListInstancesRequest{
		CompartmentId:  &q.compartment,
		DisplayName:    optText(q.name),
		LifecycleState: core.InstanceLifecycleStateEnum(q.state),
		Limit:          &q.limit,
		Page:           q.page,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("list instances: %w", err)
	}

	rows := make([][]string, 0, len(resp.Items))
	for _, item := range resp.Items {
		rows = append(rows, []string{
			text(item.DisplayName),
			string(item.LifecycleState),
			text(item.Shape),
			text(item.AvailabilityDomain),
			text(item.Id),
		})
	}

	return paged(markdownTable([]string{"name", "state", "shape", "ad", "id"}, rows), resp.OpcNextPage, len(rows))
}

func (s *Server) searchImages(ctx context.Context, q query) (*mcp.CallToolResult, any, error) {
	resp, err := s.client.Compute.ListImages(ctx, core.ListImagesRequest{
		CompartmentId:  &q.compartment,
		DisplayName:    optText(q.name),
		LifecycleState: core.ImageLifecycleStateEnum(q.state),
		Limit:          &q.limit,
		Page:           q.page,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("list images: %w", err)
	}

	rows := make([][]string, 0, len(resp.Items))
	for _, item := range resp.Items {
		rows = append(rows, []string{
			text(item.DisplayName),
			text(item.OperatingSystem),
			text(item.OperatingSystemVersion),
			string(item.LifecycleState),
			text(item.Id),
		})
	}

	return paged(markdownTable([]string{"name", "os", "version", "state", "id"}, rows), resp.OpcNextPage, len(rows))
}

func (s *Server) searchShapes(ctx context.Context, q query) (*mcp.CallToolResult, any, error) {
	if q.ad == "" {
		return nil, nil, errors.New("'availability_domain' é obrigatório para shapes")
	}

	resp, err := s.client.Compute.ListShapes(ctx, core.ListShapesRequest{
		CompartmentId:      &q.compartment,
		AvailabilityDomain: &q.ad,
		Limit:              &q.limit,
		Page:               q.page,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("list shapes: %w", err)
	}

	rows := make([][]string, 0, len(resp.Items))
	for _, item := range resp.Items {
		rows = append(rows, []string{
			text(item.Shape),
			floatText(item.Ocpus),
			floatText(item.MemoryInGBs),
		})
	}

	return paged(markdownTable([]string{"shape", "ocpus", "memory (gb)"}, rows), resp.OpcNextPage, len(rows))
}

func (s *Server) searchVcns(ctx context.Context, q query) (*mcp.CallToolResult, any, error) {
	resp, err := s.client.Network.ListVcns(ctx, core.ListVcnsRequest{
		CompartmentId:  &q.compartment,
		DisplayName:    optText(q.name),
		LifecycleState: core.VcnLifecycleStateEnum(q.state),
		Limit:          &q.limit,
		Page:           q.page,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("list vcns: %w", err)
	}

	rows := make([][]string, 0, len(resp.Items))
	for _, item := range resp.Items {
		rows = append(rows, []string{
			text(item.DisplayName),
			strings.Join(item.CidrBlocks, ", "),
			string(item.LifecycleState),
			text(item.DnsLabel),
			text(item.Id),
		})
	}

	return paged(markdownTable([]string{"name", "cidr", "state", "dns", "id"}, rows), resp.OpcNextPage, len(rows))
}

func (s *Server) searchSubnets(ctx context.Context, q query) (*mcp.CallToolResult, any, error) {
	resp, err := s.client.Network.ListSubnets(ctx, core.ListSubnetsRequest{
		CompartmentId:  &q.compartment,
		VcnId:          optText(q.vcn),
		DisplayName:    optText(q.name),
		LifecycleState: core.SubnetLifecycleStateEnum(q.state),
		Limit:          &q.limit,
		Page:           q.page,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("list subnets: %w", err)
	}

	rows := make([][]string, 0, len(resp.Items))
	for _, item := range resp.Items {
		rows = append(rows, []string{
			text(item.DisplayName),
			text(item.CidrBlock),
			string(item.LifecycleState),
			text(item.AvailabilityDomain),
			text(item.Id),
		})
	}

	return paged(markdownTable([]string{"name", "cidr", "state", "ad", "id"}, rows), resp.OpcNextPage, len(rows))
}

func (s *Server) searchSecurityLists(ctx context.Context, q query) (*mcp.CallToolResult, any, error) {
	resp, err := s.client.Network.ListSecurityLists(ctx, core.ListSecurityListsRequest{
		CompartmentId:  &q.compartment,
		VcnId:          optText(q.vcn),
		DisplayName:    optText(q.name),
		LifecycleState: core.SecurityListLifecycleStateEnum(q.state),
		Limit:          &q.limit,
		Page:           q.page,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("list security lists: %w", err)
	}

	rows := make([][]string, 0, len(resp.Items))
	for _, item := range resp.Items {
		rows = append(rows, []string{
			text(item.DisplayName),
			string(item.LifecycleState),
			intText(len(item.IngressSecurityRules)),
			intText(len(item.EgressSecurityRules)),
			text(item.Id),
		})
	}

	return paged(markdownTable([]string{"name", "state", "ingress", "egress", "id"}, rows), resp.OpcNextPage, len(rows))
}

func (s *Server) searchNsgs(ctx context.Context, q query) (*mcp.CallToolResult, any, error) {
	resp, err := s.client.Network.ListNetworkSecurityGroups(ctx, core.ListNetworkSecurityGroupsRequest{
		CompartmentId:  &q.compartment,
		VcnId:          optText(q.vcn),
		DisplayName:    optText(q.name),
		LifecycleState: core.NetworkSecurityGroupLifecycleStateEnum(q.state),
		Limit:          &q.limit,
		Page:           q.page,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("list nsgs: %w", err)
	}

	rows := make([][]string, 0, len(resp.Items))
	for _, item := range resp.Items {
		rows = append(rows, []string{
			text(item.DisplayName),
			string(item.LifecycleState),
			text(item.Id),
		})
	}

	return paged(markdownTable([]string{"name", "state", "id"}, rows), resp.OpcNextPage, len(rows))
}

func (s *Server) searchRouteTables(ctx context.Context, q query) (*mcp.CallToolResult, any, error) {
	resp, err := s.client.Network.ListRouteTables(ctx, core.ListRouteTablesRequest{
		CompartmentId:  &q.compartment,
		VcnId:          optText(q.vcn),
		DisplayName:    optText(q.name),
		LifecycleState: core.RouteTableLifecycleStateEnum(q.state),
		Limit:          &q.limit,
		Page:           q.page,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("list route tables: %w", err)
	}

	rows := make([][]string, 0, len(resp.Items))
	for _, item := range resp.Items {
		rows = append(rows, []string{
			text(item.DisplayName),
			string(item.LifecycleState),
			intText(len(item.RouteRules)),
			text(item.Id),
		})
	}

	return paged(markdownTable([]string{"name", "state", "routes", "id"}, rows), resp.OpcNextPage, len(rows))
}

func (s *Server) searchInternetGateways(ctx context.Context, q query) (*mcp.CallToolResult, any, error) {
	resp, err := s.client.Network.ListInternetGateways(ctx, core.ListInternetGatewaysRequest{
		CompartmentId:  &q.compartment,
		VcnId:          optText(q.vcn),
		DisplayName:    optText(q.name),
		LifecycleState: core.InternetGatewayLifecycleStateEnum(q.state),
		Limit:          &q.limit,
		Page:           q.page,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("list internet gateways: %w", err)
	}

	rows := make([][]string, 0, len(resp.Items))
	for _, item := range resp.Items {
		rows = append(rows, []string{
			text(item.DisplayName),
			string(item.LifecycleState),
			text(item.Id),
		})
	}

	return paged(markdownTable([]string{"name", "state", "id"}, rows), resp.OpcNextPage, len(rows))
}

func (s *Server) searchNatGateways(ctx context.Context, q query) (*mcp.CallToolResult, any, error) {
	resp, err := s.client.Network.ListNatGateways(ctx, core.ListNatGatewaysRequest{
		CompartmentId:  &q.compartment,
		VcnId:          optText(q.vcn),
		DisplayName:    optText(q.name),
		LifecycleState: core.NatGatewayLifecycleStateEnum(q.state),
		Limit:          &q.limit,
		Page:           q.page,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("list nat gateways: %w", err)
	}

	rows := make([][]string, 0, len(resp.Items))
	for _, item := range resp.Items {
		rows = append(rows, []string{
			text(item.DisplayName),
			string(item.LifecycleState),
			text(item.Id),
		})
	}

	return paged(markdownTable([]string{"name", "state", "id"}, rows), resp.OpcNextPage, len(rows))
}

func (s *Server) searchServiceGateways(ctx context.Context, q query) (*mcp.CallToolResult, any, error) {
	resp, err := s.client.Network.ListServiceGateways(ctx, core.ListServiceGatewaysRequest{
		CompartmentId:  &q.compartment,
		VcnId:          optText(q.vcn),
		LifecycleState: core.ServiceGatewayLifecycleStateEnum(q.state),
		Limit:          &q.limit,
		Page:           q.page,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("list service gateways: %w", err)
	}

	rows := make([][]string, 0, len(resp.Items))
	for _, item := range resp.Items {
		rows = append(rows, []string{
			text(item.DisplayName),
			string(item.LifecycleState),
			text(item.Id),
		})
	}

	return paged(markdownTable([]string{"name", "state", "id"}, rows), resp.OpcNextPage, len(rows))
}
