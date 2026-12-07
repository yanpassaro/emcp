package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/oracle/oci-go-sdk/v65/core"
)

func (s *Server) vcnUpdate(ctx context.Context, d actData) (*mcp.CallToolResult, any, error) {
	id, err := s.requireID(d)
	if err != nil {
		return nil, nil, err
	}

	resp, err := s.client.Network.UpdateVcn(ctx, core.UpdateVcnRequest{
		VcnId: id,
		UpdateVcnDetails: core.UpdateVcnDetails{
			DisplayName: optText(strings.TrimSpace(d.Name)),
		},
	})
	if err != nil {
		return nil, nil, fmt.Errorf("update vcn: %w", err)
	}

	return textResult(kv([]field{
		f("name", text(resp.DisplayName)),
		f("id", text(resp.Id)),
		f("state", string(resp.LifecycleState)),
	}))
}

func (s *Server) vcnDelete(ctx context.Context, d actData) (*mcp.CallToolResult, any, error) {
	id, err := s.requireID(d)
	if err != nil {
		return nil, nil, err
	}

	current, err := s.client.Network.GetVcn(ctx, core.GetVcnRequest{VcnId: id})
	if err != nil {
		return nil, nil, fmt.Errorf("get vcn: %w", err)
	}

	if err := checkName("vcn_delete", current.DisplayName, d.Name); err != nil {
		return nil, nil, err
	}

	_, err = s.client.Network.DeleteVcn(ctx, core.DeleteVcnRequest{VcnId: id})
	if err != nil {
		return nil, nil, fmt.Errorf("delete vcn %q: %w", text(current.DisplayName), err)
	}

	return textResult(fmt.Sprintf("✅ VCN %q removida.", text(current.DisplayName)))
}

func (s *Server) subnetUpdate(ctx context.Context, d actData) (*mcp.CallToolResult, any, error) {
	id, err := s.requireID(d)
	if err != nil {
		return nil, nil, err
	}

	details := core.UpdateSubnetDetails{
		DisplayName:      optText(strings.TrimSpace(d.Name)),
		RouteTableId:     optText(strings.TrimSpace(d.RouteTableID)),
		DhcpOptionsId:    optText(strings.TrimSpace(d.DhcpOptionsID)),
		SecurityListIds:  cleanIDs(d.SecurityListIDs),
	}

	resp, err := s.client.Network.UpdateSubnet(ctx, core.UpdateSubnetRequest{
		SubnetId:            id,
		UpdateSubnetDetails: details,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("update subnet: %w", err)
	}

	return textResult(kv([]field{
		f("name", text(resp.DisplayName)),
		f("id", text(resp.Id)),
		f("state", string(resp.LifecycleState)),
		f("cidr", text(resp.CidrBlock)),
	}))
}

func (s *Server) subnetDelete(ctx context.Context, d actData) (*mcp.CallToolResult, any, error) {
	id, err := s.requireID(d)
	if err != nil {
		return nil, nil, err
	}

	current, err := s.client.Network.GetSubnet(ctx, core.GetSubnetRequest{SubnetId: id})
	if err != nil {
		return nil, nil, fmt.Errorf("get subnet: %w", err)
	}

	if err := checkName("subnet_delete", current.DisplayName, d.Name); err != nil {
		return nil, nil, err
	}

	_, err = s.client.Network.DeleteSubnet(ctx, core.DeleteSubnetRequest{SubnetId: id})
	if err != nil {
		return nil, nil, fmt.Errorf("delete subnet %q: %w", text(current.DisplayName), err)
	}

	return textResult(fmt.Sprintf("✅ Subnet %q removida.", text(current.DisplayName)))
}

func (s *Server) securityListUpdate(ctx context.Context, d actData) (*mcp.CallToolResult, any, error) {
	id, err := s.requireID(d)
	if err != nil {
		return nil, nil, err
	}

	current, err := s.client.Network.GetSecurityList(ctx, core.GetSecurityListRequest{SecurityListId: id})
	if err != nil {
		return nil, nil, fmt.Errorf("get security list: %w", err)
	}

	ingress := current.IngressSecurityRules
	egress := current.EgressSecurityRules

	if d.Replace {
		ingress = nil
		egress = nil
	}

	for _, rule := range d.Rules {
		if strings.TrimSpace(rule.Destination) != "" {
			egress = append(egress, rule.egressRule(CIDR_ANY))
			continue
		}
		ingress = append(ingress, rule.ingressRule(CIDR_ANY))
	}

	if ingress == nil {
		ingress = []core.IngressSecurityRule{}
	}

	if egress == nil {
		egress = []core.EgressSecurityRule{}
	}

	resp, err := s.client.Network.UpdateSecurityList(ctx, core.UpdateSecurityListRequest{
		SecurityListId: id,
		UpdateSecurityListDetails: core.UpdateSecurityListDetails{
			DisplayName:          optText(strings.TrimSpace(d.Name)),
			IngressSecurityRules: ingress,
			EgressSecurityRules:  egress,
		},
	})
	if err != nil {
		return nil, nil, fmt.Errorf("update security list: %w", err)
	}

	return textResult(kv([]field{
		f("name", text(resp.DisplayName)),
		f("id", text(resp.Id)),
		f("ingress", intText(len(resp.IngressSecurityRules))),
		f("egress", intText(len(resp.EgressSecurityRules))),
	}))
}

func (s *Server) routeTableUpdate(ctx context.Context, d actData) (*mcp.CallToolResult, any, error) {
	id, err := s.requireID(d)
	if err != nil {
		return nil, nil, err
	}

	current, err := s.client.Network.GetRouteTable(ctx, core.GetRouteTableRequest{RtId: id})
	if err != nil {
		return nil, nil, fmt.Errorf("get route table: %w", err)
	}

	rules := current.RouteRules
	if d.Replace {
		rules = nil
	}

	destination := strings.TrimSpace(d.Destination)
	if destination != "" {
		target := strings.TrimSpace(d.Target)
		if target == "" {
			return nil, nil, errors.New("'target' é obrigatório quando 'destination' é informado")
		}

		rules = append(rules, core.RouteRule{
			Destination:     &destination,
			NetworkEntityId: &target,
			Description:     optText(strings.TrimSpace(d.Description)),
		})
	}

	if rules == nil {
		rules = []core.RouteRule{}
	}

	resp, err := s.client.Network.UpdateRouteTable(ctx, core.UpdateRouteTableRequest{
		RtId: id,
		UpdateRouteTableDetails: core.UpdateRouteTableDetails{
			DisplayName: optText(strings.TrimSpace(d.Name)),
			RouteRules:  rules,
		},
	})
	if err != nil {
		return nil, nil, fmt.Errorf("update route table: %w", err)
	}

	return textResult(kv([]field{
		f("name", text(resp.DisplayName)),
		f("id", text(resp.Id)),
		f("routes", intText(len(resp.RouteRules))),
	}))
}

func (s *Server) nsgRuleAdd(ctx context.Context, d actData) (*mcp.CallToolResult, any, error) {
	id, err := s.requireID(d)
	if err != nil {
		return nil, nil, err
	}

	if len(d.Rules) == 0 {
		return nil, nil, errors.New("'rules' é obrigatório em 'data'")
	}

	rules := make([]core.AddSecurityRuleDetails, 0, len(d.Rules))
	for _, rule := range d.Rules {
		rules = append(rules, rule.addRule(d.Direction, CIDR_ANY))
	}

	_, err = s.client.Network.AddNetworkSecurityGroupSecurityRules(ctx, core.AddNetworkSecurityGroupSecurityRulesRequest{
		NetworkSecurityGroupId: id,
		AddNetworkSecurityGroupSecurityRulesDetails: core.AddNetworkSecurityGroupSecurityRulesDetails{
			SecurityRules: rules,
		},
	})
	if err != nil {
		return nil, nil, fmt.Errorf("add nsg rules: %w", err)
	}

	return textResult(fmt.Sprintf("✅ %d regra(s) adicionada(s) ao NSG.", len(rules)))
}

func (s *Server) nsgRuleRemove(ctx context.Context, d actData) (*mcp.CallToolResult, any, error) {
	id, err := s.requireID(d)
	if err != nil {
		return nil, nil, err
	}

	ruleIDs := cleanIDs(d.RuleIDs)
	if len(ruleIDs) == 0 {
		return nil, nil, errors.New("'rule_ids' é obrigatório em 'data'")
	}

	_, err = s.client.Network.RemoveNetworkSecurityGroupSecurityRules(ctx, core.RemoveNetworkSecurityGroupSecurityRulesRequest{
		NetworkSecurityGroupId: id,
		RemoveNetworkSecurityGroupSecurityRulesDetails: core.RemoveNetworkSecurityGroupSecurityRulesDetails{
			SecurityRuleIds: ruleIDs,
		},
	})
	if err != nil {
		return nil, nil, fmt.Errorf("remove nsg rules: %w", err)
	}

	return textResult(fmt.Sprintf("✅ %d regra(s) removida(s) do NSG.", len(ruleIDs)))
}

func (s *Server) gatewayUpdate(ctx context.Context, d actData) (*mcp.CallToolResult, any, error) {
	id, err := s.requireID(d)
	if err != nil {
		return nil, nil, err
	}

	kind, err := gatewayKind(*id)
	if err != nil {
		return nil, nil, err
	}

	name := optText(strings.TrimSpace(d.Name))

	switch kind {
	case "internet":
		resp, err := s.client.Network.UpdateInternetGateway(ctx, core.UpdateInternetGatewayRequest{
			IgId: id,
			UpdateInternetGatewayDetails: core.UpdateInternetGatewayDetails{
				DisplayName: name,
				IsEnabled:   d.Enabled,
			},
		})
		if err != nil {
			return nil, nil, fmt.Errorf("update internet gateway: %w", err)
		}
		return gatewayResult(resp.DisplayName, resp.Id, string(resp.LifecycleState))
	case "nat":
		resp, err := s.client.Network.UpdateNatGateway(ctx, core.UpdateNatGatewayRequest{
			NatGatewayId: id,
			UpdateNatGatewayDetails: core.UpdateNatGatewayDetails{
				DisplayName: name,
			},
		})
		if err != nil {
			return nil, nil, fmt.Errorf("update nat gateway: %w", err)
		}
		return gatewayResult(resp.DisplayName, resp.Id, string(resp.LifecycleState))
	}

	resp, err := s.client.Network.UpdateServiceGateway(ctx, core.UpdateServiceGatewayRequest{
		ServiceGatewayId: id,
		UpdateServiceGatewayDetails: core.UpdateServiceGatewayDetails{
			DisplayName: name,
		},
	})
	if err != nil {
		return nil, nil, fmt.Errorf("update service gateway: %w", err)
	}

	return gatewayResult(resp.DisplayName, resp.Id, string(resp.LifecycleState))
}

func (s *Server) gatewayDelete(ctx context.Context, d actData) (*mcp.CallToolResult, any, error) {
	id, err := s.requireID(d)
	if err != nil {
		return nil, nil, err
	}

	kind, err := gatewayKind(*id)
	if err != nil {
		return nil, nil, err
	}

	name, err := s.gatewayName(ctx, kind, id)
	if err != nil {
		return nil, nil, err
	}

	if err := checkName("gateway_delete", name, d.Name); err != nil {
		return nil, nil, err
	}

	switch kind {
	case "internet":
		_, err = s.client.Network.DeleteInternetGateway(ctx, core.DeleteInternetGatewayRequest{IgId: id})
	case "nat":
		_, err = s.client.Network.DeleteNatGateway(ctx, core.DeleteNatGatewayRequest{NatGatewayId: id})
	default:
		_, err = s.client.Network.DeleteServiceGateway(ctx, core.DeleteServiceGatewayRequest{ServiceGatewayId: id})
	}

	if err != nil {
		return nil, nil, fmt.Errorf("delete %s gateway %q: %w", kind, text(name), err)
	}

	return textResult(fmt.Sprintf("✅ Gateway %q removido.", text(name)))
}

func (s *Server) gatewayName(ctx context.Context, kind string, id *string) (*string, error) {
	switch kind {
	case "internet":
		resp, err := s.client.Network.GetInternetGateway(ctx, core.GetInternetGatewayRequest{IgId: id})
		if err != nil {
			return nil, fmt.Errorf("get internet gateway: %w", err)
		}
		return resp.DisplayName, nil
	case "nat":
		resp, err := s.client.Network.GetNatGateway(ctx, core.GetNatGatewayRequest{NatGatewayId: id})
		if err != nil {
			return nil, fmt.Errorf("get nat gateway: %w", err)
		}
		return resp.DisplayName, nil
	}

	resp, err := s.client.Network.GetServiceGateway(ctx, core.GetServiceGatewayRequest{ServiceGatewayId: id})
	if err != nil {
		return nil, fmt.Errorf("get service gateway: %w", err)
	}

	return resp.DisplayName, nil
}

func (s *Server) dhcpUpdate(ctx context.Context, d actData) (*mcp.CallToolResult, any, error) {
	id, err := s.requireID(d)
	if err != nil {
		return nil, nil, err
	}

	resp, err := s.client.Network.UpdateDhcpOptions(ctx, core.UpdateDhcpOptionsRequest{
		DhcpId: id,
		UpdateDhcpDetails: core.UpdateDhcpDetails{
			DisplayName: optText(strings.TrimSpace(d.Name)),
		},
	})
	if err != nil {
		return nil, nil, fmt.Errorf("update dhcp options: %w", err)
	}

	return textResult(kv([]field{
		f("name", text(resp.DisplayName)),
		f("id", text(resp.Id)),
		f("state", string(resp.LifecycleState)),
	}))
}

func gatewayResult(name, id *string, state string) (*mcp.CallToolResult, any, error) {
	return textResult(kv([]field{
		f("name", text(name)),
		f("id", text(id)),
		f("state", state),
	}))
}

func cleanIDs(values []string) []string {
	ids := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		ids = append(ids, value)
	}
	return ids
}
