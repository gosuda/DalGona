package rpc

import "time"

const (
	ExecTimeout        = 120 * time.Second
	ExecStopBudget     = 8 * time.Second
	ExecSetupAllowance = 10 * time.Second
	ExecTransitMargin  = 7 * time.Second

	WorkspaceExecDeadline = ExecTimeout + ExecStopBudget + ExecSetupAllowance
)
