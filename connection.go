package deshi

import "github.com/afrase/deshi/internal/connect"

type (
	// Connection is a server and how to use it.
	Connection = connect.Connection
	// API is a way to speak to a server.
	API = connect.API
	// Model is a model that a connection has.
	Model = connect.Model
	// Limits are what is known of a model's size, in tokens. 0 is unknown.
	Limits = connect.Limits
)

// The three APIs.
const (
	APIMessages  = connect.Messages  // Anthropic Messages
	APIResponses = connect.Responses // OpenAI Responses
	APIChat      = connect.Chat      // OpenAI Chat Completions
)
