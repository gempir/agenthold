package acpstore

import (
	"testing"
)

const sampleRegistry = `{
  "version": "1.0.0",
  "agents": [
    {
      "id": "goose",
      "name": "Goose",
      "version": "1.2.0",
      "description": "Open source coding agent by Block",
      "authors": ["Block"],
      "license": "Apache-2.0",
      "website": "https://block.github.io/goose",
      "distribution": {
        "binary": {
          "linux-x86_64": {"archive": "https://example.com/goose-x64.tar.gz", "cmd": "./goose", "args": ["acp"]},
          "linux-aarch64": {"archive": "https://example.com/goose-arm64.tar.gz", "cmd": "goose", "args": ["acp"]}
        }
      }
    },
    {
      "id": "mistral-vibe",
      "name": "Mistral Vibe",
      "version": "3.1.0",
      "description": "Mistral CLI coding agent",
      "authors": ["Mistral AI"],
      "distribution": {
        "uvx": {"package": "mistral-vibe==3.1.0", "args": ["acp"]}
      }
    },
    {
      "id": "bad-agent",
      "name": "Bad Agent",
      "version": "1.0.0",
      "description": "Should be dropped because http:// and unpinned npx",
      "distribution": {
        "binary": {
          "linux-x86_64": {"archive": "http://insecure.example.com/x.tar.gz", "cmd": "../escape"}
        },
        "npx": {"package": "unpinned-pkg"}
      }
    },
    {
      "id": "codex-acp",
      "name": "Codex",
      "version": "2.6.0",
      "description": "Built-in harness duplicate",
      "distribution": {
        "npx": {"package": "@agentclientprotocol/codex-acp@2.6.0"}
      }
    }
  ]
}`

func TestDecodeIndexValidatesAndDropsUnsafeEntries(t *testing.T) {
	idx, err := DecodeIndex([]byte(sampleRegistry))
	if err != nil {
		t.Fatal(err)
	}
	if idx.Version != "1.0.0" {
		t.Fatalf("version = %q", idx.Version)
	}
	if len(idx.Agents) != 3 {
		t.Fatalf("expected 3 valid agents, got %d: %+v", len(idx.Agents), idx.Agents)
	}
	for _, a := range idx.Agents {
		if a.ID == "bad-agent" {
			t.Fatal("bad-agent should have been filtered out")
		}
	}
}
