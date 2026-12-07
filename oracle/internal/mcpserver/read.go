package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/oracle/oci-go-sdk/v65/core"
)

type readInput struct {
	Action string   `json:"action" jsonschema:"instances, vcns, subnets, security_lists, nsgs, route_tables, internet_gateways, nat_gateways or service_gateways (required)."`
	Data   readData `json:"data,omitempty" jsonschema:"Options for the chosen action; fields that do not apply are ignored."`
}

type readData struct {
	ID string `json:"id,omitempty" jsonschema:"OCID of the resource (required)."`
}

func (s *Server) read(ctx context.Context, _ *mcp.CallToolRequest, in readInput) (*mcp.CallToolResult, any, error) {
	action := strings.ToLower(strings.TrimSpace(in.Action))
	if action == "" {
		return nil, nil, errors.New("'action' é obrigatório")
	}

	id := strings.TrimSpace(in.Data.ID)
	if id == "" {
		return nil, nil, errors.New("'id' é obrigatório em 'data'")
	}

	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

	switch action {
	case "instances":
		return s.readInstance(ctx, id)
	case "vcns":
		return s.readVcn(ctx, id)
	case "subnets":
		return s.readSubnet(ctx, id)
	case "security_lists":
		return s.readSecurityList(ctx, id)
	case "nsgs":
		return s.readNsg(ctx, id)
	case "route_tables":
		return s.readRouteTable(ctx, id)
	case "internet_gateways":
		return s.readInternetGateway(ctx, id)
	case "nat_gateways":
		return s.readNatGateway(ctx, id)
	case "service_gateways":
		return s.readServiceGateway(ctx, id)
	}

	return nil, nil, fmt.Errorf("'action' inválido: %s", READ_RESOURCES)
}

func (s *Server) readInstance(ctx context.Context, id string) (*mcp.CallToolResult, any, error) {
	resp, err := s.client.Compute.GetInstance(ctx, core.GetInstanceRequest{InstanceId: &id})
	if err != nil {
		return nil, nil, fmt.Errorf("get instance: %w", err)
	}

	body := kv([]field{
		f("name", text(resp.DisplayName)),
		f("id", text(resp.Id)),
		f("state", string(resp.LifecycleState)),
		f("shape", text(resp.Shape)),
		f("ad", text(resp.AvailabilityDomain)),
		f("region", text(resp.Region)),
		f("compartment", text(resp.CompartmentId)),
		f("created", timeText(resp.TimeCreated)),
	})

	vnics, err := s.readInstanceVnics(ctx, resp.CompartmentId, id)
	if err != nil {
		return nil, nil, err
	}

	return textResult(fmt.Sprintf("%s\n%s", body, section("vnics", vnics)))
}

func (s *Server) readInstanceVnics(ctx context.Context, compartment *string, instanceID string) (string, error) {
	if compartment == nil {
		return "", nil
	}

	resp, err := s.client.Compute.ListVnicAttachments(ctx, core.ListVnicAttachmentsRequest{
		CompartmentId: compartment,
		InstanceId:    &instanceID,
	})
	if err != nil {
		return "", fmt.Errorf("list vnic attachments: %w", err)
	}

	rows := make([][]string, 0, len(resp.Items))
	for _, attachment := range resp.Items {
		if attachment.VnicId == nil {
			continue
		}

		vnic, err := s.client.Network.GetVnic(ctx, core.GetVnicRequest{VnicId: attachment.VnicId})
		if err != nil {
			return "", fmt.Errorf("get vnic %s: %w", text(attachment.VnicId), err)
		}

		rows = append(rows, []string{
			text(vnic.DisplayName),
			text(vnic.PrivateIp),
			text(vnic.PublicIp),
			text(vnic.SubnetId),
			strings.Join(vnic.NsgIds, ", "),
			text(vnic.MacAddress),
		})
	}

	return markdownTable([]string{"vnic", "private ip", "public ip", "subnet", "nsgs", "mac"}, rows), nil
}

func (s *Server) readVcn(ctx context.Context, id string) (*mcp.CallToolResult, any, error) {
	resp, err := s.client.Network.GetVcn(ctx, core.GetVcnRequest{VcnId: &id})
	if err != nil {
		return nil, nil, fmt.Errorf("get vcn: %w", err)
	}

	body := kv([]field{
		f("name", text(resp.DisplayName)),
		f("id", text(resp.Id)),
		f("state", string(resp.LifecycleState)),
		f("compartment", text(resp.CompartmentId)),
		f("cidr", strings.Join(resp.CidrBlocks, ", ")),
		f("dns label", text(resp.DnsLabel)),
		f("default route table", text(resp.DefaultRouteTableId)),
		f("default security list", text(resp.DefaultSecurityListId)),
		f("default dhcp options", text(resp.DefaultDhcpOptionsId)),
		f("created", timeText(resp.TimeCreated)),
	})

	return textResult(body)
}

func (s *Server) readSubnet(ctx context.Context, id string) (*mcp.CallToolResult, any, error) {
	resp, err := s.client.Network.GetSubnet(ctx, core.GetSubnetRequest{SubnetId: &id})
	if err != nil {
		return nil, nil, fmt.Errorf("get subnet: %w", err)
	}

	body := kv([]field{
		f("name", text(resp.DisplayName)),
		f("id", text(resp.Id)),
		f("state", string(resp.LifecycleState)),
		f("compartment", text(resp.CompartmentId)),
		f("vcn", text(resp.VcnId)),
		f("cidr", text(resp.CidrBlock)),
		f("ad", text(resp.AvailabilityDomain)),
		f("dns label", text(resp.DnsLabel)),
		f("public ip allowed", allowedText(resp.ProhibitPublicIpOnVnic)),
		f("route table", text(resp.RouteTableId)),
		f("security lists", strings.Join(resp.SecurityListIds, ", ")),
		f("dhcp options", text(resp.DhcpOptionsId)),
		f("created", timeText(resp.TimeCreated)),
	})

	return textResult(body)
}

func (s *Server) readSecurityList(ctx context.Context, id string) (*mcp.CallToolResult, any, error) {
	resp, err := s.client.Network.GetSecurityList(ctx, core.GetSecurityListRequest{SecurityListId: &id})
	if err != nil {
		return nil, nil, fmt.Errorf("get security list: %w", err)
	}

	body := kv([]field{
		f("name", text(resp.DisplayName)),
		f("id", text(resp.Id)),
		f("state", string(resp.LifecycleState)),
		f("compartment", text(resp.CompartmentId)),
		f("vcn", text(resp.VcnId)),
	})

	ingress := markdownTable([]string{"proto", "source", "ports", "stateless", "description"}, ingressRows(resp.IngressSecurityRules))
	egress := markdownTable([]string{"proto", "destination", "ports", "stateless", "description"}, egressRows(resp.EgressSecurityRules))

	return textResult(fmt.Sprintf("%s\n%s\n%s", body, section("ingress", ingress), section("egress", egress)))
}

func (s *Server) readNsg(ctx context.Context, id string) (*mcp.CallToolResult, any, error) {
	resp, err := s.client.Network.GetNetworkSecurityGroup(ctx, core.GetNetworkSecurityGroupRequest{NetworkSecurityGroupId: &id})
	if err != nil {
		return nil, nil, fmt.Errorf("get nsg: %w", err)
	}

	rules, err := s.client.Network.ListNetworkSecurityGroupSecurityRules(ctx, core.ListNetworkSecurityGroupSecurityRulesRequest{
		NetworkSecurityGroupId: &id,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("list nsg rules: %w", err)
	}

	body := kv([]field{
		f("name", text(resp.DisplayName)),
		f("id", text(resp.Id)),
		f("state", string(resp.LifecycleState)),
		f("compartment", text(resp.CompartmentId)),
		f("vcn", text(resp.VcnId)),
	})

	table := markdownTable([]string{"dir", "proto", "source", "destination", "ports", "stateless", "description"}, nsgRows(rules.Items))

	return textResult(fmt.Sprintf("%s\n%s", body, section("rules", table)))
}

func (s *Server) readRouteTable(ctx context.Context, id string) (*mcp.CallToolResult, any, error) {
	resp, err := s.client.Network.GetRouteTable(ctx, core.GetRouteTableRequest{RtId: &id})
	if err != nil {
		return nil, nil, fmt.Errorf("get route table: %w", err)
	}

	body := kv([]field{
		f("name", text(resp.DisplayName)),
		f("id", text(resp.Id)),
		f("state", string(resp.LifecycleState)),
		f("compartment", text(resp.CompartmentId)),
		f("vcn", text(resp.VcnId)),
	})

	routes := markdownTable([]string{"destination", "target", "type"}, routeRows(resp.RouteRules))

	return textResult(fmt.Sprintf("%s\n%s", body, section("routes", routes)))
}

func (s *Server) readInternetGateway(ctx context.Context, id string) (*mcp.CallToolResult, any, error) {
	resp, err := s.client.Network.GetInternetGateway(ctx, core.GetInternetGatewayRequest{IgId: &id})
	if err != nil {
		return nil, nil, fmt.Errorf("get internet gateway: %w", err)
	}

	body := kv([]field{
		f("name", text(resp.DisplayName)),
		f("id", text(resp.Id)),
		f("state", string(resp.LifecycleState)),
		f("compartment", text(resp.CompartmentId)),
		f("vcn", text(resp.VcnId)),
	})

	return textResult(body)
}

func (s *Server) readNatGateway(ctx context.Context, id string) (*mcp.CallToolResult, any, error) {
	resp, err := s.client.Network.GetNatGateway(ctx, core.GetNatGatewayRequest{NatGatewayId: &id})
	if err != nil {
		return nil, nil, fmt.Errorf("get nat gateway: %w", err)
	}

	body := kv([]field{
		f("name", text(resp.DisplayName)),
		f("id", text(resp.Id)),
		f("state", string(resp.LifecycleState)),
		f("compartment", text(resp.CompartmentId)),
		f("vcn", text(resp.VcnId)),
	})

	return textResult(body)
}

func (s *Server) readServiceGateway(ctx context.Context, id string) (*mcp.CallToolResult, any, error) {
	resp, err := s.client.Network.GetServiceGateway(ctx, core.GetServiceGatewayRequest{ServiceGatewayId: &id})
	if err != nil {
		return nil, nil, fmt.Errorf("get service gateway: %w", err)
	}

	body := kv([]field{
		f("name", text(resp.DisplayName)),
		f("id", text(resp.Id)),
		f("state", string(resp.LifecycleState)),
		f("compartment", text(resp.CompartmentId)),
		f("vcn", text(resp.VcnId)),
	})

	return textResult(body)
}
