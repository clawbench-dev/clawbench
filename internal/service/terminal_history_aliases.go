package service

import "clawbench/internal/terminal"

// Terminal command history now lives with the rest of the terminal package
// (internal/terminal), which already owned the shell-history reader and the
// command filters this store applies.

type TerminalCommand = terminal.TerminalCommand

var (
	RecordTerminalCommand = terminal.RecordTerminalCommand
	ListTerminalCommands  = terminal.ListTerminalCommands
	DeleteTerminalCommand = terminal.DeleteTerminalCommand
	ClearTerminalHistory  = terminal.ClearTerminalHistory
	SyncTerminalHistory   = terminal.SyncTerminalHistory
)
