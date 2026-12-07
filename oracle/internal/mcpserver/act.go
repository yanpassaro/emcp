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
	Action string  `json:"action" jsonschema:"start, stop, softstop, reset or softreset (required)."`
	Data   actData `json:"data,omitempty" jsonschema:"Options for the chosen action; fields that do not apply are ignored."`
}

type actData struct {
	InstanceID string `json:"instance_id,omitempty" jsonschema:"OCID of the instance (required)."`
	Confirm    bool   `json:"confirm,omitempty" jsonschema:"Must be true to execute the action."`
}

func (s *Server) act(ctx context.Context, _ *mcp.CallToolRequest, in actInput) (*mcp.CallToolResult, any, error) {
	action := strings.ToLower(strings.TrimSpace(in.Action))
	if action == "" {
		return nil, nil, errors.New("'action' é obrigatório")
	}

	op, err := instanceAction(action)
	if err != nil {
		return nil, nil, err
	}

	id := strings.TrimSpace(in.Data.InstanceID)
	if id == "" {
		return nil, nil, errors.New("'instance_id' é obrigatório em 'data'")
	}

	if !in.Data.Confirm {
		return nil, nil, errors.New("confirme a operação com 'confirm': true em 'data'")
	}

	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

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
