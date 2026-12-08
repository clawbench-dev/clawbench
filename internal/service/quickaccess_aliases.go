package service

import "clawbench/internal/quickaccess"

// Quick commands, chat quick-send presets, key bindings and the TTS summary
// cache live in internal/quickaccess. These aliases keep the service.Xxx names
// the terminal plugin, the chat handler and the tests already use.
type (
	QuickCommand      = quickaccess.QuickCommand
	ChatQuickSendItem = quickaccess.ChatQuickSendItem
	KeyConfigItem     = quickaccess.KeyConfigItem
)

var (
	QuickCommandHelpers       = quickaccess.QuickCommandHelpers
	ChatQuickSendHelpers      = quickaccess.ChatQuickSendHelpers
	GetTTSSummaryByMessageID  = quickaccess.GetTTSSummaryByMessageID
	SaveTTSSummaryByMessageID = quickaccess.SaveTTSSummaryByMessageID
	GetQuickCommands          = quickaccess.GetQuickCommands
	AddQuickCommand           = quickaccess.AddQuickCommand
	UpdateQuickCommand        = quickaccess.UpdateQuickCommand
	DeleteQuickCommand        = quickaccess.DeleteQuickCommand
	ReorderQuickCommands      = quickaccess.ReorderQuickCommands
	GetChatQuickSend          = quickaccess.GetChatQuickSend
	AddChatQuickSend          = quickaccess.AddChatQuickSend
	UpdateChatQuickSend       = quickaccess.UpdateChatQuickSend
	DeleteChatQuickSend       = quickaccess.DeleteChatQuickSend
	ReorderChatQuickSend      = quickaccess.ReorderChatQuickSend
	GetQuickSendCommands      = quickaccess.GetQuickSendCommands
	GetKeyConfig              = quickaccess.GetKeyConfig
	ReplaceKeyConfig          = quickaccess.ReplaceKeyConfig
)
