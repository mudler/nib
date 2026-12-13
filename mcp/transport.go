package mcp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/mudler/nib/plugin"

	"github.com/mudler/nib/types"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type filesystemTransport struct{ mcp.Transport }

// IsFilesystemTransport identifies nib's filesystem client without trusting
// a remote server's choice of name or advertised tools.
func IsFilesystemTransport(t mcp.Transport) bool {
	_, ok := t.(filesystemTransport)
	return ok
}

// The in-memory servers below run until ctx ends. A server whose ctx is
// cancelled at exit returns context.Canceled, which is shutdown, not a
// failure, so it is not reported. Whether a server sees that or its client
// closing first depends on goroutine timing.
func StartTransports(ctx context.Context, cfg types.Config, shellJobs *ShellJobs, limits *OutputLimitsPolicy, artifacts *ArtifactStore) ([]mcp.Transport, error) {
	if shellJobs == nil {
		shellJobs = NewShellJobsInDir(cfg.WorkingDir)
	}
	if cfg.Sandbox != "" {
		if err := shellJobs.SetSandbox(cfg.Sandbox); err != nil {
			return nil, err
		}
	}
	if limits == nil {
		limits = NewOutputLimitsPolicy(cfg.ToolOutputLimits)
	}
	if artifacts == nil {
		artifacts = NewArtifactStoreIn(filepath.Join(plugin.BaseDirIn(cfg.BaseDir), "sessions"))
		context.AfterFunc(ctx, func() { _ = artifacts.Close() })
	}
	// Set MCP servers
	bashMCPServerTransport, bashMCPServerClient := mcp.NewInMemoryTransports()

	go func() {
		if err := startBashMCPServer(ctx, bashMCPServerTransport, shellJobs.mgr, limits, artifacts); err != nil && !errors.Is(err, context.Canceled) {
			fmt.Fprintf(os.Stderr, "MCP server error: %v\n", err)
		}
	}()

	// Start filesystem MCP server
	filesystemMCPServerTransport, filesystemMCPServerClient := mcp.NewInMemoryTransports()

	go func() {
		if err := StartFileSystemMCPServer(ctx, filesystemMCPServerTransport, cfg.WorkingDir, limits, artifacts); err != nil && !errors.Is(err, context.Canceled) {
			fmt.Fprintf(os.Stderr, "Filesystem MCP server error: %v\n", err)
		}
	}()

	// Start web MCP server (web_fetch + web_search)
	webMCPServerTransport, webClient := mcp.NewInMemoryTransports()
	webMCPServerClient := &webModelTransport{Transport: webClient, current: cfg.ResolvedMainModel}

	go func() {
		if err := startWebMCPServer(ctx, webMCPServerTransport, cfg, webMCPServerClient.model); err != nil && !errors.Is(err, context.Canceled) {
			fmt.Fprintf(os.Stderr, "Web MCP server error: %v\n", err)
		}
	}()

	transports := []mcp.Transport{bashMCPServerClient, filesystemTransport{filesystemMCPServerClient}, webMCPServerClient}

	// Start the computer_use MCP server only when desktop control is armed
	// (opt-in). It proxies to the cua-driver over stdio.
	if cfg.Computer.Enabled {
		computerServerTransport, computerClient := mcp.NewInMemoryTransports()
		go func() {
			if err := StartComputerMCPServer(ctx, computerServerTransport, cfg); err != nil && !errors.Is(err, context.Canceled) {
				fmt.Fprintf(os.Stderr, "computer MCP server error: %v\n", err)
			}
		}()
		transports = append(transports, computerClient)
	}

	// Start the browser MCP server only when browser automation is armed
	// (opt-in). It drives a headed, persistent-profile Chrome via chromedp.
	if cfg.Browser.Enabled {
		browserServerTransport, browserClient := mcp.NewInMemoryTransports()
		go func() {
			if err := StartBrowserMCPServer(ctx, browserServerTransport, cfg); err != nil && !errors.Is(err, context.Canceled) {
				fmt.Fprintf(os.Stderr, "browser MCP server error: %v\n", err)
			}
		}()
		transports = append(transports, browserClient)
	}

	return transports, nil
}
