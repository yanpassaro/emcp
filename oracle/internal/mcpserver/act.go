package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/oracle/oci-go-sdk/v65/core"
)

type actInput struct {
	Action string  `json:"action" jsonschema:"Network actions or instance power actions (see the tool description)."`
	Data   actData `json:"data,omitempty" jsonschema:"Options for the chosen action; fields that do not apply are ignored."`
}

type actData struct {
	ID               string     `json:"id,omitempty" jsonschema:"OCID of the resource being changed."`
	InstanceID       string     `json:"instance_id,omitempty" jsonschema:"OCID of the instance (start, stop, softstop, reset, softreset)."`
	Confirm          bool       `json:"confirm,omitempty" jsonschema:"Must be true to execute the action."`
	CompartmentID    string     `json:"compartment_id,omitempty" jsonschema:"Compartment OCID (default: OCI_COMPARTMENT_ID)."`
	Name             string     `json:"name,omitempty" jsonschema:"Display name: base name for network_create, new name for *_update, and the required match for *_delete."`
	Cidr             string     `json:"cidr,omitempty" jsonschema:"network_create: VCN CIDR block, e.g. 10.10.0.0/16."`
	SubnetCidr       string     `json:"subnet_cidr,omitempty" jsonschema:"network_create: subnet CIDR block, e.g. 10.10.1.0/24."`
	DnsLabel         string     `json:"dns_label,omitempty" jsonschema:"network_create: optional VCN DNS label (required for the VCN resolver)."`
	Public           *bool      `json:"public,omitempty" jsonschema:"network_create: create an internet gateway and a public subnet (default true)."`
	Ports            []int      `json:"ports,omitempty" jsonschema:"network_create: TCP ingress ports allowed from the VCN source (default 22)."`
	Target           string     `json:"target,omitempty" jsonschema:"route_table_update: OCID of the route target, usually a gateway."`
	Destination      string     `json:"destination,omitempty" jsonschema:"route_table_update: destination CIDR of the new route."`
	RouteTableID     string     `json:"route_table_id,omitempty" jsonschema:"subnet_update: OCID of the route table to attach."`
	DhcpOptionsID    string     `json:"dhcp_options_id,omitempty" jsonschema:"subnet_update: OCID of the DHCP options to attach."`
	SecurityListIDs  []string   `json:"security_list_ids,omitempty" jsonschema:"subnet_update: OCIDs of the security lists to attach."`
	Rules            []ruleData `json:"rules,omitempty" jsonschema:"security_list_update and nsg_rule_add: rules to add."`
	RuleIDs          []string   `json:"rule_ids,omitempty" jsonschema:"nsg_rule_remove: OCIDs of the NSG security rules to remove."`
	Direction        string     `json:"direction,omitempty" jsonschema:"nsg_rule_add: ingress (default) or egress."`
	Replace          bool       `json:"replace,omitempty" jsonschema:"security_list_update and route_table_update: replace all rules instead of appending."`
	Enabled          *bool      `json:"enabled,omitempty" jsonschema:"gateway_update: internet gateway enabled flag."`
	Description      string     `json:"description,omitempty" jsonschema:"route_table_update: optional rule description."`
}

func (s *Server) act(ctx context.Context, _ *mcp.CallToolRequest, in actInput) (*mcp.CallToolResult, any, error) {
	action := strings.ToLower(strings.TrimSpace(in.Action))
	if action == "" {
		return nil, nil, errors.New("'action' é obrigatório")
	}

	if !knownAct(action) {
		return nil, nil, fmt.Errorf("'action' inválido: %s", ACT_ACTIONS)
	}

	if !in.Data.Confirm {
		return nil, nil, errors.New("confirme a operação com 'confirm': true em 'data'")
	}

	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

	switch action {
	case "network_create":
		return s.networkCreate(ctx, in.Data)
	case "vcn_update":
		return s.vcnUpdate(ctx, in.Data)
	case "vcn_delete":
		return s.vcnDelete(ctx, in.Data)
	case "subnet_update":
		return s.subnetUpdate(ctx, in.Data)
	case "subnet_delete":
		return s.subnetDelete(ctx, in.Data)
	case "security_list_update":
		return s.securityListUpdate(ctx, in.Data)
	case "route_table_update":
		return s.routeTableUpdate(ctx, in.Data)
	case "nsg_rule_add":
		return s.nsgRuleAdd(ctx, in.Data)
	case "nsg_rule_remove":
		return s.nsgRuleRemove(ctx, in.Data)
	case "gateway_update":
		return s.gatewayUpdate(ctx, in.Data)
	case "gateway_delete":
		return s.gatewayDelete(ctx, in.Data)
	case "dhcp_update":
		return s.dhcpUpdate(ctx, in.Data)
	}

	return s.instancePower(ctx, action, in.Data)
}

func (s *Server) instancePower(ctx context.Context, action string, d actData) (*mcp.CallToolResult, any, error) {
	id := strings.TrimSpace(d.InstanceID)
	if id == "" {
		return nil, nil, errors.New("'instance_id' é obrigatório em 'data'")
	}

	op, err := instanceAction(action)
	if err != nil {
		return nil, nil, err
	}

	resp, err := s.client.Compute.InstanceAction(ctx, core.InstanceActionRequest{
		InstanceId: &id,
		Action:     op,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("instance %s: %w", action, err)
	}

	body := kv([]field{
		f("name", text(resp.DisplayName)),
		f("id", text(resp.Id)),
		f("state", string(resp.LifecycleState)),
	})

	return textResult(body)
}

func knownAct(action string) bool {
	switch action {
	case "network_create", "vcn_update", "vcn_delete", "subnet_update", "subnet_delete",
		"security_list_update", "route_table_update", "nsg_rule_add", "nsg_rule_remove",
		"gateway_update", "gateway_delete", "dhcp_update":
		return true
	}

	_, err := instanceAction(action)
	return err == nil
}

func instanceAction(action string) (core.InstanceActionActionEnum, error) {
	switch action {
	case "start":
		return core.InstanceActionActionStart, nil
	case "stop":
		return core.InstanceActionActionStop, nil
	case "softstop":
		return core.InstanceActionActionSoftstop, nil
	case "reset":
		return core.InstanceActionActionReset, nil
	case "softreset":
		return core.InstanceActionActionSoftreset, nil
	}

	return "", fmt.Errorf("'action' inválido: %s", OPERATIONS)
}

func actAllowed() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("OCI_ALLOW_ACT"))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}
