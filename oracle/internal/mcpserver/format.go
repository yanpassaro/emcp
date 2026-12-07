package mcpserver

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/core"
)

type field struct {
	name  string
	value string
}

func f(name, value string) field {
	return field{name: name, value: value}
}

func markdownTable(headers []string, rows [][]string) string {
	if len(rows) == 0 {
		return "Nenhum item encontrado."
	}

	b := strings.Builder{}
	b.WriteString("| ")
	b.WriteString(strings.Join(headers, " | "))
	b.WriteString(" |\n")

	seps := make([]string, len(headers))
	for i := range seps {
		seps[i] = "---"
	}

	b.WriteString("| ")
	b.WriteString(strings.Join(seps, " | "))
	b.WriteString(" |\n")

	for _, row := range rows {
		cells := make([]string, len(headers))
		for i := range headers {
			if i < len(row) {
				cells[i] = clean(row[i])
			}
		}
		b.WriteString("| ")
		b.WriteString(strings.Join(cells, " | "))
		b.WriteString(" |\n")
	}

	return b.String()
}

func kv(fields []field) string {
	rows := make([][]string, 0, len(fields))
	for _, item := range fields {
		rows = append(rows, []string{item.name, item.value})
	}
	return markdownTable([]string{"campo", "valor"}, rows)
}

func section(title, body string) string {
	return fmt.Sprintf("### %s\n\n%s", title, body)
}

func clean(value string) string {
	value = strings.ReplaceAll(value, "\n", " ")
	value = strings.ReplaceAll(value, "|", "\\|")
	return strings.TrimSpace(value)
}

func text(value *string) string {
	if value == nil {
		return ""
	}
	return strings.TrimSpace(*value)
}

func optText(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func intText(value int) string {
	return strconv.Itoa(value)
}

func floatText(value *float32) string {
	if value == nil {
		return ""
	}
	return strconv.FormatFloat(float64(*value), 'f', -1, 32)
}

func boolText(value *bool) string {
	if value == nil {
		return ""
	}

	if *value {
		return "sim"
	}
	return "não"
}

func allowedText(prohibited *bool) string {
	if prohibited == nil {
		return ""
	}

	if *prohibited {
		return "não"
	}
	return "sim"
}

func timeText(value *common.SDKTime) string {
	if value == nil {
		return ""
	}
	return value.Time.Format(time.RFC3339)
}

func protocolName(value *string) string {
	switch text(value) {
	case "all":
		return "all"
	case "6":
		return "tcp"
	case "17":
		return "udp"
	case "1":
		return "icmp"
	case "58":
		return "icmpv6"
	}

	return text(value)
}

func ports(tcp *core.TcpOptions, udp *core.UdpOptions) string {
	if tcp != nil {
		if tcp.DestinationPortRange != nil {
			return portRange(tcp.DestinationPortRange)
		}
	}

	if udp != nil {
		if udp.DestinationPortRange != nil {
			return portRange(udp.DestinationPortRange)
		}
	}

	return ""
}

func portRange(value *core.PortRange) string {
	if value == nil {
		return ""
	}

	low := intValue(value.Min)
	high := intValue(value.Max)

	if low == 0 {
		if high == 0 {
			return ""
		}
	}

	if low == high {
		return intText(low)
	}

	return fmt.Sprintf("%d-%d", low, high)
}

func intValue(value *int) int {
	if value == nil {
		return 0
	}
	return *value
}

func ingressRows(rules []core.IngressSecurityRule) [][]string {
	rows := make([][]string, 0, len(rules))
	for _, rule := range rules {
		rows = append(rows, []string{
			protocolName(rule.Protocol),
			text(rule.Source),
			ports(rule.TcpOptions, rule.UdpOptions),
			boolText(rule.IsStateless),
			text(rule.Description),
		})
	}
	return rows
}

func egressRows(rules []core.EgressSecurityRule) [][]string {
	rows := make([][]string, 0, len(rules))
	for _, rule := range rules {
		rows = append(rows, []string{
			protocolName(rule.Protocol),
			text(rule.Destination),
			ports(rule.TcpOptions, rule.UdpOptions),
			boolText(rule.IsStateless),
			text(rule.Description),
		})
	}
	return rows
}

func nsgRows(rules []core.SecurityRule) [][]string {
	rows := make([][]string, 0, len(rules))
	for _, rule := range rules {
		rows = append(rows, []string{
			string(rule.Direction),
			protocolName(rule.Protocol),
			text(rule.Source),
			text(rule.Destination),
			ports(rule.TcpOptions, rule.UdpOptions),
			boolText(rule.IsStateless),
			text(rule.Description),
		})
	}
	return rows
}

func routeRows(rules []core.RouteRule) [][]string {
	rows := make([][]string, 0, len(rules))
	for _, rule := range rules {
		rows = append(rows, []string{
			text(rule.Destination),
			text(rule.NetworkEntityId),
			string(rule.RouteType),
		})
	}
	return rows
}
