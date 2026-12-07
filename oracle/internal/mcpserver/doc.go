package mcpserver

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const DOC_OVERVIEW = `## Overview

Oracle Cloud Infrastructure (OCI) server for compute and networking.

| tool | write | purpose |
|---|---|---|
| oci_doc | no | This documentation |
| oci_search | no | List resources in a compartment |
| oci_read | no | Read one resource by OCID |
| oci_act | yes | Instance power actions and network changes |

Every action takes an 'action' string plus a 'data' object. Fields in 'data'
that do not apply to the chosen action are ignored.

Authentication uses the standard OCI config file (~/.oci/config), or the file
at OCI_CONFIG_FILE with profile OCI_PROFILE. When no config file exists, the
environment provider reads OCI_tenancy_ocid, OCI_user_ocid, OCI_fingerprint,
OCI_private_key_path and OCI_region.

| variable | meaning |
|---|---|
| OCI_COMPARTMENT_ID | compartment used when data.compartment_id is omitted |
| OCI_TIMEOUT_SECONDS | per-call timeout, default 60 |
| OCI_ALLOW_ACT | enables the oci_act tool when 1/true/yes/on |

Behaviour worth knowing:

- List calls are per compartment. Child compartments are not included, so a
  tenancy-wide view requires one call per compartment.
- data.display_name is an exact match in the OCI API, not a substring.
- Lists are paginated. When more results exist the output ends with
  "next_page: <token>"; send that token back in data.page.
- OCIDs are returned so results can be chained into oci_read. The OCID type
  prefix (for example ocid1.subnet.) identifies the resource kind.
- oci_search never returns IP addresses; oci_read instances does.
`

const DOC_SEARCH = `## oci_search

Lists resources. Read-only.

| action | columns |
|---|---|
| instances | name, state, shape, ad, id |
| images | name, os, version, state, id |
| shapes | shape, ocpus, memory (gb) |
| vcns | name, cidr, state, dns, id |
| subnets | name, cidr, state, ad, id |
| security_lists | name, state, ingress, egress, id |
| nsgs | name, state, id |
| route_tables | name, state, routes, id |
| internet_gateways | name, state, id |
| nat_gateways | name, state, id |
| service_gateways | name, state, id |

Data fields:

| field | meaning |
|---|---|
| compartment_id | compartment OCID (default: OCI_COMPARTMENT_ID) |
| vcn_id | narrows subnets, security lists, nsgs, route tables and gateways |
| display_name | exact display name filter |
| lifecycle_state | e.g. RUNNING, STOPPED, AVAILABLE |
| availability_domain | required for shapes |
| limit | page size, 1-100, default 50 |
| page | token from a previous response |

Example:

    {"action": "subnets", "data": {"vcn_id": "ocid1.vcn...", "limit": 20}}
`

const DOC_READ = `## oci_read

Reads a single resource by OCID. Read-only.

| action | extra content |
|---|---|
| instances | name, state, shape, ad, region, compartment, created, plus every VNIC with private IP, public IP, subnet, NSGs and MAC |
| vcns | cidr, dns label, default route table, default security list, default dhcp options |
| subnets | cidr, ad, dns label, public ip allowed, route table, security lists, dhcp options |
| security_lists | ingress and egress rule tables |
| nsgs | rule table, read with ListNetworkSecurityGroupSecurityRules |
| route_tables | route rule table |
| internet_gateways | name, state, compartment, vcn |
| nat_gateways | name, state, compartment, vcn |
| service_gateways | name, state, compartment, vcn |

Data fields: only id, the OCID of the resource.

Example:

    {"action": "security_lists", "data": {"id": "ocid1.securitylist..."}}
`

const DOC_ACT = `## oci_act

Every action requires data.confirm = true. Actions that delete also require
data.name to match the current display name of the resource, which prevents
deleting the wrong resource.

Instance power actions use data.instance_id:

    start, stop, softstop, reset, softreset

Network creation, in a single call, runs: VCN, internet gateway, route table
with 0.0.0.0/0, security list, subnet.

| action | data |
|---|---|
| network_create | name, cidr, subnet_cidr (required); public, ports, dns_label, compartment_id |

With public = false it skips the gateway and the route, opens ingress only from
the VCN CIDR and sets prohibit_public_ip_on_vnic. ports defaults to [22] and
applies to TCP only.

Network edits, all requiring data.id:

| action | data |
|---|---|
| vcn_update | name |
| vcn_delete | name |
| subnet_update | name, route_table_id, dhcp_options_id, security_list_ids |
| subnet_delete | name |
| security_list_update | name, rules, replace |
| route_table_update | name, destination, target, description, replace |
| nsg_rule_add | rules, direction |
| nsg_rule_remove | rule_ids |
| gateway_update | name, enabled (internet gateway only) |
| gateway_delete | name |
| dhcp_update | name |

A rule looks like:

    {"protocol": "tcp", "source": "10.0.0.0/8", "port": 8080}

| field | meaning |
|---|---|
| protocol | tcp (default), udp, icmp or all |
| source | ingress CIDR, default 0.0.0.0/0 |
| destination | when present the rule is egress instead of ingress |
| port | single port; omit for no port restriction |
| min, max | port range when it is not a single port |
| description | optional label |

Important semantics:

- UpdateSecurityList and UpdateRouteTable replace the whole rule collection.
  security_list_update and route_table_update therefore read the current rules
  and append the new ones. Set replace = true to clear before applying.
- nsg_rule_add and nsg_rule_remove use the granular NSG operations and are
  atomic.
- gateway_update and gateway_delete discover the gateway type from the OCID
  prefix: internetgateway, natgateway or servicegateway.
- dhcp_update only renames; DHCP options themselves are not editable.
- vcn cidr and dns_label are immutable after creation.
- Deletion happens in reverse order: subnet first, then security list, route
  table and gateway, and the VCN last. OCI does not cascade.
- A failed network_create leaves the already created resources behind. The
  error names the step and lists what exists.
`

const DOC_EXAMPLES = `## Examples

List running instances:

    {"action": "instances", "data": {"lifecycle_state": "RUNNING"}}

Read an instance with its IPs:

    {"action": "instances", "data": {"id": "ocid1.instance..."}}

Create a public network:

    {"action": "network_create",
     "data": {"name": "lab", "cidr": "10.10.0.0/16",
             "subnet_cidr": "10.10.1.0/24", "public": true,
             "ports": [22, 443], "confirm": true}}

Add a rule to a security list, keeping the existing ones:

    {"action": "security_list_update",
     "data": {"id": "ocid1.securitylist...",
             "rules": [{"port": 8080, "source": "10.0.0.0/8"}],
             "confirm": true}}

Remove every rule from that security list:

    {"action": "security_list_update",
     "data": {"id": "ocid1.securitylist...", "replace": true,
             "confirm": true}}

Add an egress rule to an NSG:

    {"action": "nsg_rule_add",
     "data": {"id": "ocid1.networksecuritygroup...", "direction": "egress",
             "rules": [{"destination": "10.0.0.0/16", "protocol": "all"}],
             "confirm": true}}
`

const DOC_ERRORS = `## Common errors

| error | meaning |
|---|---|
| NotAuthorizedOrNotFound | Missing IAM policy, or the resource is in another compartment. OCI reports 403 as 404 on purpose |
| NotAuthenticated / signature errors | Key and fingerprint in ~/.oci/config do not match |
| "'action' é obrigatório" | data was sent without action |
| "'compartment_id' é obrigatório" | No data.compartment_id and no OCI_COMPARTMENT_ID |
| "'confirm': true" | A write action was sent without confirmation |
| "'name' não confere" | A delete was sent with a name different from the real display name |
| CannotDeleteSecurityList / CannotDeleteVcn | Dependents still exist; delete in reverse order |

IAM policies that cover these tools:

    allow group mcp_readers to read instances in compartment X
    allow group mcp_readers to read virtual-network-family in compartment X
    allow group mcp_operators to manage instances in compartment X
    allow group mcp_operators to manage virtual-network-family in compartment X
`

type docInput struct {
	Topic string `json:"topic,omitempty" jsonschema:"search, read, act, examples or errors. Empty returns the whole document."`
}

func (s *Server) doc(_ context.Context, _ *mcp.CallToolRequest, in docInput) (*mcp.CallToolResult, any, error) {
	switch strings.ToLower(strings.TrimSpace(in.Topic)) {
	case "":
		return textResult(fmt.Sprintf("%s\n%s\n%s\n%s\n%s\n%s", DOC_OVERVIEW, DOC_SEARCH, DOC_READ, s.actDoc(), DOC_EXAMPLES, DOC_ERRORS))
	case "search":
		return textResult(DOC_SEARCH)
	case "read":
		return textResult(DOC_READ)
	case "act":
		return textResult(s.actDoc())
	case "examples":
		return textResult(DOC_EXAMPLES)
	case "errors":
		return textResult(DOC_ERRORS)
	}

	return nil, nil, fmt.Errorf("'topic' inválido: use search, read, act, examples ou errors")
}

func (s *Server) actDoc() string {
	if actAllowed() {
		return fmt.Sprintf("%s\n**Status:** enabled.\n", DOC_ACT)
	}

	return fmt.Sprintf("%s\n**Status:** disabled. Set OCI_ALLOW_ACT=1 and restart the server to register oci_act.\n", DOC_ACT)
}
