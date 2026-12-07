package oci

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/core"
)

const (
	DEFAULT_PROFILE         = "DEFAULT"
	DEFAULT_TIMEOUT_SECONDS = 60
	ENV_PREFIX              = "OCI"
	ENV_CONFIG_FILE         = "OCI_CONFIG_FILE"
	ENV_TENANCY_OCID        = "OCI_TENANCY_OCID"
	DEFAULT_CONFIG_DIR      = ".oci"
	DEFAULT_CONFIG_NAME     = "config"
)

type Config struct {
	ConfigFile    string
	Profile       string
	CompartmentID string
	Timeout       time.Duration
}

type Client struct {
	Compute       core.ComputeClient
	Network       core.VirtualNetworkClient
	compartmentID string
	timeout       time.Duration
}

func New(cfg Config) (*Client, error) {
	provider, err := provider(cfg)
	if err != nil {
		return nil, err
	}

	compute, err := core.NewComputeClientWithConfigurationProvider(provider)
	if err != nil {
		return nil, fmt.Errorf("compute: %w", err)
	}

	network, err := core.NewVirtualNetworkClientWithConfigurationProvider(provider)
	if err != nil {
		return nil, fmt.Errorf("network: %w", err)
	}

	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DEFAULT_TIMEOUT_SECONDS * time.Second
	}

	return &Client{
		Compute:       compute,
		Network:       network,
		compartmentID: cfg.CompartmentID,
		timeout:       timeout,
	}, nil
}

func (c *Client) CompartmentID() string {
	return c.compartmentID
}

func (c *Client) Timeout() time.Duration {
	return c.timeout
}

func provider(cfg Config) (common.ConfigurationProvider, error) {
	file := cmp.Or(cfg.ConfigFile, os.Getenv(ENV_CONFIG_FILE))
	if file != "" {
		return common.ConfigurationProviderFromFileWithProfile(file, cmp.Or(cfg.Profile, DEFAULT_PROFILE), "")
	}

	tenancy := os.Getenv(ENV_TENANCY_OCID)
	if tenancy != "" {
		return common.ConfigurationProviderEnvironmentVariables(ENV_PREFIX, ""), nil
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("home: %w", err)
	}

	path := filepath.Join(home, DEFAULT_CONFIG_DIR, DEFAULT_CONFIG_NAME)
	return common.ConfigurationProviderFromFileWithProfile(path, cmp.Or(cfg.Profile, DEFAULT_PROFILE), "")
}
