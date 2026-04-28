package model

import (
	"context"
	"encoding/json"
)

type Call struct {
	Provider       string
	Model          string
	Effort         string
	Mode           string
	Prompt         string
	WorkspaceRoot  string
	AllowOutsideGit bool
	OutputDir      string
	SchemaJSON     string
}

type Broker interface {
	Check(ctx context.Context, provider string) error
	Run(ctx context.Context, call Call) (json.RawMessage, error)
}
