package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"ntdsk.com/oracle/internal/mcpserver"
	"ntdsk.com/oracle/internal/oci"
)

const (
	ENV_TIMEOUT_SECONDS = "OCI_TIMEOUT_SECONDS"
	ENV_CONFIG_FILE     = "OCI_CONFIG_FILE"
	ENV_PROFILE         = "OCI_PROFILE"
	ENV_COMPARTMENT_ID  = "OCI_COMPARTMENT_ID"
	DEFAULT_TIMEOUT     = 60
)

func main() {
	setupLog("oracle")
	log.Println("oracle-mcp iniciado (stdio).")

	client, err := oci.New(oci.Config{
		ConfigFile:    strings.TrimSpace(os.Getenv(ENV_CONFIG_FILE)),
		Profile:       strings.TrimSpace(os.Getenv(ENV_PROFILE)),
		CompartmentID: strings.TrimSpace(os.Getenv(ENV_COMPARTMENT_ID)),
		Timeout:       timeout(),
	})
	if err != nil {
		die(err)
	}

	server := mcp.NewServer(&mcp.Implementation{Name: "oracle-mcp", Version: "0.1.0"}, nil)
	mcpserver.New(client).Register(server)

	if err := server.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		log.Printf("oracle-mcp stopped: %v", err)
	}
}

func timeout() time.Duration {
	value := strings.TrimSpace(os.Getenv(ENV_TIMEOUT_SECONDS))
	if value == "" {
		return DEFAULT_TIMEOUT * time.Second
	}

	seconds, err := strconv.Atoi(value)
	if err != nil {
		die(fmt.Errorf("%s inválido: %w", ENV_TIMEOUT_SECONDS, err))
	}

	if seconds <= 0 {
		return DEFAULT_TIMEOUT * time.Second
	}

	return time.Duration(seconds) * time.Second
}

func die(err error) {
	log.Printf("erro na configuração do OCI: %v", err)
	fmt.Fprintf(os.Stderr, "oracle-mcp: %v\n", err)
	os.Exit(1)
}

func setupLog(server string) {
	baseDir := filepath.Join(userLocalDir(), "mcp", server)
	logDir := filepath.Join(baseDir, "logs")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		log.SetOutput(os.Stderr)
		log.Printf("Aviso: não foi possível criar diretório de log em %s: %v", logDir, err)
		return
	}

	name := fmt.Sprintf("%s-%s.log", server, time.Now().Format("2006-01-02_15-04-05"))
	logPath := filepath.Join(logDir, name)
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		log.SetOutput(os.Stderr)
		log.Printf("Aviso: não foi possível criar log em %s: %v", logPath, err)
		return
	}

	log.SetOutput(f)
}

func userLocalDir() string {
	home := os.Getenv("USERPROFILE")
	if home != "" {
		return filepath.Join(home, ".local", "share")
	}

	home = os.Getenv("HOME")
	if home != "" {
		return filepath.Join(home, ".local", "share")
	}

	return "."
}
