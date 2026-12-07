package mcpserver

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/oracle/oci-go-sdk/v65/core"
)

const (
	DEFAULT_NETWORK_PORT = 22
	GATEWAY_SUFFIX       = "-igw"
	ROUTE_SUFFIX         = "-rt"
	SECURITY_SUFFIX      = "-sl"
	SUBNET_SUFFIX        = "-subnet"
	PROTOCOL_TCP         = "6"
	PROTOCOL_UDP         = "17"
	PROTOCOL_ICMP        = "1"
	PROTOCOL_ALL         = "all"
	CIDR_ANY             = "0.0.0.0/0"
	OCID_INTERNET        = "ocid1.internetgateway."
	OCID_NAT             = "ocid1.natgateway."
	OCID_SERVICE         = "ocid1.servicegateway."
)

type ruleData struct {
	Protocol    string `json:"protocol,omitempty" jsonschema:"tcp (default), udp, icmp or all."`
	Source      string `json:"source,omitempty" jsonschema:"Ingress source CIDR (default: 0.0.0.0/0)."`
	Destination string `json:"destination,omitempty" jsonschema:"Egress destination CIDR (default: 0.0.0.0/0)."`
	Port        int    `json:"port,omitempty" jsonschema:"Single port; 0 means no port restriction."`
	Min         int    `json:"min,omitempty" jsonschema:"Port range start, when different from port."`
	Max         int    `json:"max,omitempty" jsonschema:"Port range end, when different from port."`
	Description string `json:"description,omitempty" jsonschema:"Optional rule description."`
}

func (s *Server) networkCreate(ctx context.Context, d actData) (*mcp.CallToolResult, any, error) {
	name := strings.TrimSpace(d.Name)
	if name == "" {
		return nil, nil, errors.New("'name' é obrigatório em 'data'")
	}

	cidr := strings.TrimSpace(d.Cidr)
	if cidr == "" {
		return nil, nil, errors.New("'cidr' é obrigatório em 'data'")
	}

	if err := validateCIDR("cidr", cidr); err != nil {
		return nil, nil, err
	}

	subnetCidr := strings.TrimSpace(d.SubnetCidr)
	if subnetCidr == "" {
		return nil, nil, errors.New("'subnet_cidr' é obrigatório em 'data'")
	}

	if err := validateCIDR("subnet_cidr", subnetCidr); err != nil {
		return nil, nil, err
	}

	compartment := cmp.Or(strings.TrimSpace(d.CompartmentID), s.client.CompartmentID())
	if compartment == "" {
		return nil, nil, errors.New("'compartment_id' é obrigatório (ou defina OCI_COMPARTMENT_ID)")
	}

	public := true
	if d.Public != nil {
		public = *d.Public
	}

	rows := [][]string{}

	vcn, err := s.client.Network.CreateVcn(ctx, core.CreateVcnRequest{
		CreateVcnDetails: core.CreateVcnDetails{
			CompartmentId: &compartment,
			CidrBlock:     &cidr,
			DisplayName:   &name,
			DnsLabel:      optText(strings.TrimSpace(d.DnsLabel)),
		},
	})
	if err != nil {
		return nil, nil, fmt.Errorf("create vcn %q: %w", name, err)
	}

	rows = append(rows, []string{"vcn", text(vcn.DisplayName), text(vcn.Id)})

	routeTableID := vcn.DefaultRouteTableId
	anyCidr := CIDR_ANY

	if public {
		gatewayName := fmt.Sprintf("%s%s", name, GATEWAY_SUFFIX)
		enabled := true

		gateway, err := s.client.Network.CreateInternetGateway(ctx, core.CreateInternetGatewayRequest{
			CreateInternetGatewayDetails: core.CreateInternetGatewayDetails{
				CompartmentId: &compartment,
				VcnId:         vcn.Id,
				DisplayName:   &gatewayName,
				IsEnabled:     &enabled,
			},
		})
		if err != nil {
			return nil, nil, fmt.Errorf("create internet gateway %q: %w (já criado: %s)", gatewayName, err, createdList(rows))
		}

		rows = append(rows, []string{"internet gateway", text(gateway.DisplayName), text(gateway.Id)})

		routeName := fmt.Sprintf("%s%s", name, ROUTE_SUFFIX)
		route, err := s.client.Network.CreateRouteTable(ctx, core.CreateRouteTableRequest{
			CreateRouteTableDetails: core.CreateRouteTableDetails{
				CompartmentId: &compartment,
				VcnId:         vcn.Id,
				DisplayName:   &routeName,
				RouteRules: []core.RouteRule{
					{
						Destination:     &anyCidr,
						NetworkEntityId: gateway.Id,
					},
				},
			},
		})
		if err != nil {
			return nil, nil, fmt.Errorf("create route table %q: %w (já criado: %s)", routeName, err, createdList(rows))
		}

		rows = append(rows, []string{"route table", text(route.DisplayName), text(route.Id)})
		routeTableID = route.Id
	}

	source := CIDR_ANY
	if !public {
		source = cidr
	}

	ports := d.Ports
	if len(ports) == 0 {
		ports = []int{DEFAULT_NETWORK_PORT}
	}

	ingress := make([]core.IngressSecurityRule, 0, len(ports))
	for _, port := range ports {
		ingress = append(ingress, core.IngressSecurityRule{
			Protocol: optText(PROTOCOL_TCP),
			Source:   &source,
			TcpOptions: &core.TcpOptions{
				DestinationPortRange: &core.PortRange{Min: &port, Max: &port},
			},
		})
	}

	securityName := fmt.Sprintf("%s%s", name, SECURITY_SUFFIX)
	securityList, err := s.client.Network.CreateSecurityList(ctx, core.CreateSecurityListRequest{
		CreateSecurityListDetails: core.CreateSecurityListDetails{
			CompartmentId:        &compartment,
			VcnId:                vcn.Id,
			DisplayName:          &securityName,
			IngressSecurityRules: ingress,
			EgressSecurityRules: []core.EgressSecurityRule{
				{
					Protocol:    optText(PROTOCOL_ALL),
					Destination: &anyCidr,
				},
			},
		},
	})
	if err != nil {
		return nil, nil, fmt.Errorf("create security list %q: %w (já criado: %s)", securityName, err, createdList(rows))
	}

	rows = append(rows, []string{"security list", text(securityList.DisplayName), text(securityList.Id)})

	subnetName := fmt.Sprintf("%s%s", name, SUBNET_SUFFIX)
	prohibit := !public

	subnetDetails := core.CreateSubnetDetails{
		CompartmentId:          &compartment,
		VcnId:                  vcn.Id,
		CidrBlock:              &subnetCidr,
		DisplayName:            &subnetName,
		RouteTableId:           routeTableID,
		ProhibitPublicIpOnVnic: &prohibit,
	}

	if securityList.Id != nil {
		subnetDetails.SecurityListIds = []string{*securityList.Id}
	}

	subnet, err := s.client.Network.CreateSubnet(ctx, core.CreateSubnetRequest{
		CreateSubnetDetails: subnetDetails,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("create subnet %q: %w (já criado: %s)", subnetName, err, createdList(rows))
	}

	rows = append(rows, []string{"subnet", text(subnet.DisplayName), text(subnet.Id)})

	return textResult(markdownTable([]string{"etapa", "nome", "id"}, rows))
}

func (r ruleData) ingressRule(defaultSource string) core.IngressSecurityRule {
	source := cmp.Or(strings.TrimSpace(r.Source), defaultSource)
	return core.IngressSecurityRule{
		Protocol:    protocolOf(r.Protocol),
		Source:      &source,
		TcpOptions:  tcpOptionsOf(r),
		Description: optText(strings.TrimSpace(r.Description)),
	}
}

func (r ruleData) egressRule(defaultDestination string) core.EgressSecurityRule {
	destination := cmp.Or(strings.TrimSpace(r.Destination), defaultDestination)
	return core.EgressSecurityRule{
		Protocol:    protocolOf(r.Protocol),
		Destination: &destination,
		TcpOptions:  tcpOptionsOf(r),
		Description: optText(strings.TrimSpace(r.Description)),
	}
}

func (r ruleData) addRule(direction, defaultCIDR string) core.AddSecurityRuleDetails {
	rule := core.AddSecurityRuleDetails{
		Direction:   core.AddSecurityRuleDetailsDirectionIngress,
		Protocol:    protocolOf(r.Protocol),
		TcpOptions:  tcpOptionsOf(r),
		Description: optText(strings.TrimSpace(r.Description)),
	}

	if !strings.EqualFold(strings.TrimSpace(direction), "egress") {
		source := cmp.Or(strings.TrimSpace(r.Source), defaultCIDR)
		rule.Source = &source
		return rule
	}

	destination := cmp.Or(strings.TrimSpace(r.Destination), defaultCIDR)
	rule.Direction = core.AddSecurityRuleDetailsDirectionEgress
	rule.Destination = &destination

	return rule
}

func protocolOf(value string) *string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "tcp":
		return optText(PROTOCOL_TCP)
	case "udp":
		return optText(PROTOCOL_UDP)
	case "icmp":
		return optText(PROTOCOL_ICMP)
	case "all":
		return optText(PROTOCOL_ALL)
	}

	return optText(strings.TrimSpace(value))
}

func tcpOptionsOf(r ruleData) *core.TcpOptions {
	ports := rangeOf(r)
	if ports == nil {
		return nil
	}
	return &core.TcpOptions{DestinationPortRange: ports}
}

func rangeOf(r ruleData) *core.PortRange {
	low := r.Port
	if low == 0 {
		low = r.Min
	}

	high := r.Port
	if high == 0 {
		high = r.Max
	}

	if low == 0 {
		if high == 0 {
			return nil
		}
	}

	if high == 0 {
		high = low
	}

	return &core.PortRange{Min: &low, Max: &high}
}

func validateCIDR(name, value string) error {
	_, _, err := net.ParseCIDR(value)
	if err != nil {
		return fmt.Errorf("'%s' inválido: %w", name, err)
	}
	return nil
}

func createdList(rows [][]string) string {
	names := make([]string, 0, len(rows))
	for _, row := range rows {
		if len(row) < 2 {
			continue
		}
		names = append(names, row[1])
	}
	return strings.Join(names, ", ")
}

func (s *Server) requireID(d actData) (*string, error) {
	id := strings.TrimSpace(d.ID)
	if id == "" {
		return nil, errors.New("'id' é obrigatório em 'data'")
	}
	return &id, nil
}

func checkName(action string, current *string, want string) error {
	name := strings.TrimSpace(want)
	if name == "" {
		return fmt.Errorf("%s exige 'name' igual ao display name do recurso", action)
	}

	if text(current) != name {
		return fmt.Errorf("'name' não confere: informado %q, o recurso é %q", name, text(current))
	}

	return nil
}

func gatewayKind(id string) (string, error) {
	switch {
	case strings.HasPrefix(id, OCID_INTERNET):
		return "internet", nil
	case strings.HasPrefix(id, OCID_NAT):
		return "nat", nil
	case strings.HasPrefix(id, OCID_SERVICE):
		return "service", nil
	}

	return "", errors.New("gateway não reconhecido: use um OCID de internetgateway, natgateway ou servicegateway")
}
