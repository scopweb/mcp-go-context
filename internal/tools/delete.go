package tools

import (
	"encoding/json"
	"fmt"
)

// DeleteMemoryHandler permanently removes a memory by key.
func DeleteMemoryHandler(args json.RawMessage, server interface{}) (interface{}, error) {
	var params struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, fmt.Errorf("invalid parameters: %w", err)
	}
	if params.Key == "" {
		return createErrorResponse("key is required")
	}

	srv, ok := server.(ServerInterface)
	if !ok {
		return createErrorResponse("Server interface error")
	}
	mem := srv.GetMemory()
	if mem == nil {
		return createErrorResponse("Memory not available")
	}

	// Use the Delete method if available on the concrete type
	if deleter, ok := mem.(interface{ Delete(string) error }); ok {
		if err := deleter.Delete(params.Key); err != nil {
			return createErrorResponse(err.Error())
		}
		return textResponse(fmt.Sprintf("Deleted memory '%s'", params.Key)), nil
	}

	return createErrorResponse("Delete not supported by memory backend")
}
