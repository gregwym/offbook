package model

type MCPKeyKind uint8

const (
	MCPReport MCPKeyKind = iota
	MCPDebug
	MCPUnified
)
