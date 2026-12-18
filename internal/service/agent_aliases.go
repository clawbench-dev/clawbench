package service

import "clawbench/internal/agentstore"

// Agent persistence lives in internal/agentstore: it is CRUD over the agents
// table plus the name/duplicate rules, and owns no runtime state. These aliases
// keep the service.Xxx names the handlers and main already use.

type (
	AgentUsageCounts        = agentstore.AgentUsageCounts
	AgentPatch              = agentstore.AgentPatch
	ConfigOptionsModelPatch = agentstore.ConfigOptionsModelPatch
)

var (
	ErrAgentNameTaken     = agentstore.ErrAgentNameTaken
	ErrAgentNameReserved  = agentstore.ErrAgentNameReserved
	ErrAcpCommandRequired = agentstore.ErrAcpCommandRequired
	ErrAcpCommandTooLong  = agentstore.ErrAcpCommandTooLong
	MaxAcpCommandBytes    = agentstore.MaxAcpCommandBytes
)

var (
	IsUserNickname           = agentstore.IsUserNickname
	AgentNameTaken           = agentstore.AgentNameTaken
	LoadAgentsFromDB         = agentstore.LoadAgentsFromDB
	SaveAgent                = agentstore.SaveAgent
	DeleteAgent              = agentstore.DeleteAgent
	GetAgentUsage            = agentstore.GetAgentUsage
	GetAllAgentUsage         = agentstore.GetAllAgentUsage
	MarkAgentACPInitialized  = agentstore.MarkAgentACPInitialized
	ClearAgentACPInitialized = agentstore.ClearAgentACPInitialized
	PatchAgent               = agentstore.PatchAgent
	PatchAgentFields         = agentstore.PatchAgentFields
	ReorderAgents            = agentstore.ReorderAgents
	LoadAgentsIntoMemory     = agentstore.LoadAgentsIntoMemory
	DuplicateAgent           = agentstore.DuplicateAgent
	CreateCustomACPAgent     = agentstore.CreateCustomACPAgent
	// 名单清理：删掉一个 MCP 服务 / 技能 / 知识库之后，把它从所有智能体的
	// 清单里摘掉（否则同名复活会把旧勾选套到新东西上）。
	PruneKBCollections = agentstore.PruneKBCollections
	PruneMCPServers    = agentstore.PruneMCPServers
	PruneSkillNames    = agentstore.PruneSkillNames
)
