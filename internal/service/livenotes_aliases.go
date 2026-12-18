package service

import "clawbench/internal/livenotes"

// AI meeting notes (live notes) live in internal/livenotes: recording, diarising,
// artifacts, minutes/proofread generation and the share plumbing they need.
// None of it touches a running chat session.
//
// The service.Xxx names below are what the handlers, the live plugin and the
// tests already call.

const (
	ArtifactErrAudio            = livenotes.ArtifactErrAudio
	ArtifactErrBudget           = livenotes.ArtifactErrBudget
	ArtifactErrIO               = livenotes.ArtifactErrIO
	ArtifactErrImport           = livenotes.ArtifactErrImport
	ArtifactErrInterrupted      = livenotes.ArtifactErrInterrupted
	ArtifactErrModel            = livenotes.ArtifactErrModel
	ArtifactErrNoSource         = livenotes.ArtifactErrNoSource
	ArtifactErrSTT              = livenotes.ArtifactErrSTT
	ArtifactErrTimeout          = livenotes.ArtifactErrTimeout
	ArtifactJobFailed           = livenotes.ArtifactJobFailed
	ArtifactJobIdle             = livenotes.ArtifactJobIdle
	ArtifactJobQueued           = livenotes.ArtifactJobQueued
	ArtifactJobRunning          = livenotes.ArtifactJobRunning
	ArtifactMinutes             = livenotes.ArtifactMinutes
	ArtifactRevised             = livenotes.ArtifactRevised
	ArtifactTranscript          = livenotes.ArtifactTranscript
	LiveNoteFileArchiveDir      = livenotes.LiveNoteFileArchiveDir
	LiveNoteFileCopyMaxBytes    = livenotes.LiveNoteFileCopyMaxBytes
	LiveNoteFileCopyMaxCount    = livenotes.LiveNoteFileCopyMaxCount
	LiveNoteFileCueID           = livenotes.LiveNoteFileCueID
	LiveNoteFileManifestName    = livenotes.LiveNoteFileManifestName
	LiveNoteMeetingAudioFile    = livenotes.LiveNoteMeetingAudioFile
	LiveNoteMixChannel          = livenotes.LiveNoteMixChannel
	LiveNoteRecordingDirName    = livenotes.LiveNoteRecordingDirName
	LiveNoteScreenCueID         = livenotes.LiveNoteScreenCueID
	LiveNoteShotDirName         = livenotes.LiveNoteShotDirName
	LiveNoteShotMaxPerMeeting   = livenotes.LiveNoteShotMaxPerMeeting
	LiveNoteShotReasonChange    = livenotes.LiveNoteShotReasonChange
	LiveNoteShotReasonFile      = livenotes.LiveNoteShotReasonFile
	LiveNoteShotReasonManual    = livenotes.LiveNoteShotReasonManual
	LiveNoteShotReasonSharer    = livenotes.LiveNoteShotReasonSharer
	LiveNoteShotReasonSpeech    = livenotes.LiveNoteShotReasonSpeech
	LiveNoteShotReasonSwitch    = livenotes.LiveNoteShotReasonSwitch
	LiveNotesDir                = livenotes.LiveNotesDir
	LiveNotesStatusFailed       = livenotes.LiveNotesStatusFailed
	LiveNotesStatusGenerating   = livenotes.LiveNotesStatusGenerating
	LiveNotesStatusIdle         = livenotes.LiveNotesStatusIdle
	LiveNotesStatusReady        = livenotes.LiveNotesStatusReady
	RegenModeASR                = livenotes.RegenModeASR
	RegenModeModel              = livenotes.RegenModeModel
	RegenModeRender             = livenotes.RegenModeRender
	RegenReasonDownstream       = livenotes.RegenReasonDownstream
	RegenReasonMissing          = livenotes.RegenReasonMissing
	RegenReasonPending          = livenotes.RegenReasonPending
	RegenReasonStale            = livenotes.RegenReasonStale
	RegenReasonTarget           = livenotes.RegenReasonTarget
	RegenWarnAudioBaseEstimated = livenotes.RegenWarnAudioBaseEstimated
	RegenWarnAudioIncomplete    = livenotes.RegenWarnAudioIncomplete
	RegenWarnAudioUnavailable   = livenotes.RegenWarnAudioUnavailable
	RegenWarnMixedAudioOnly     = livenotes.RegenWarnMixedAudioOnly
)

const (
	LiveNoteAudioWindowMS        = livenotes.LiveNoteAudioWindowMS
	LiveNoteRecordingMaxBytes    = livenotes.LiveNoteRecordingMaxBytes
	RegenWarnOverwriteTranscript = livenotes.RegenWarnOverwriteTranscript
)

type (
	ArtifactKind            = livenotes.ArtifactKind
	ArtifactState           = livenotes.ArtifactState
	LiveNote                = livenotes.LiveNote
	LiveNoteAudioChannel    = livenotes.LiveNoteAudioChannel
	LiveNoteAudioChunk      = livenotes.LiveNoteAudioChunk
	LiveNoteAudioMerge      = livenotes.LiveNoteAudioMerge
	LiveNoteChannelFile     = livenotes.LiveNoteChannelFile
	LiveNoteChatMessage     = livenotes.LiveNoteChatMessage
	LiveNoteFile            = livenotes.LiveNoteFile
	LiveNoteMeetingInfo     = livenotes.LiveNoteMeetingInfo
	LiveNoteMinutesContext  = livenotes.LiveNoteMinutesContext
	LiveNoteScreenShare     = livenotes.LiveNoteScreenShare
	LiveNoteSegment         = livenotes.LiveNoteSegment
	LiveNoteShot            = livenotes.LiveNoteShot
	LiveNotesMinutesOptions = livenotes.LiveNotesMinutesOptions
	LiveNotesPaths          = livenotes.LiveNotesPaths
	LiveNotesReviseInput    = livenotes.LiveNotesReviseInput
	LiveNotesSpeaker        = livenotes.LiveNotesSpeaker
	MeetingArtifactView     = livenotes.MeetingArtifactView
	MeetingGeneration       = livenotes.MeetingGeneration
	MeetingRecord           = livenotes.MeetingRecord
	RegenBlock              = livenotes.RegenBlock
	RegenPlan               = livenotes.RegenPlan
	RegenState              = livenotes.RegenState
	RegenStep               = livenotes.RegenStep
)

var (
	ArtifactKinds                = livenotes.ArtifactKinds
	ErrLiveNoteArtifactKind      = livenotes.ErrLiveNoteArtifactKind
	ErrLiveNoteArtifactTooLarge  = livenotes.ErrLiveNoteArtifactTooLarge
	ErrLiveNoteAudioMissing      = livenotes.ErrLiveNoteAudioMissing
	ErrLiveNoteFileTooBig        = livenotes.ErrLiveNoteFileTooBig
	ErrLiveNoteImport            = livenotes.ErrLiveNoteImport
	ErrLiveNoteReviseFormat      = livenotes.ErrLiveNoteReviseFormat
	ErrLiveNoteSTT               = livenotes.ErrLiveNoteSTT
	ErrLiveNoteSessionNotFound   = livenotes.ErrLiveNoteSessionNotFound
	ErrLiveNotesBudget           = livenotes.ErrLiveNotesBudget
	ErrLiveNotesEmpty            = livenotes.ErrLiveNotesEmpty
	ErrMeetingNotFound           = livenotes.ErrMeetingNotFound
	ErrSummaryModelNotConfigured = livenotes.ErrSummaryModelNotConfigured
)

var (
	AppendLiveNoteAudio                    = livenotes.AppendLiveNoteAudio
	AppendLiveNoteChat                     = livenotes.AppendLiveNoteChat
	AppendLiveNoteSegment                  = livenotes.AppendLiveNoteSegment
	AppendLiveNoteShot                     = livenotes.AppendLiveNoteShot
	ArchiveLiveNoteFiles                   = livenotes.ArchiveLiveNoteFiles
	ArtifactJobActive                      = livenotes.ArtifactJobActive
	ArtifactStatesForToken                 = livenotes.ArtifactStatesForToken
	ArtifactStatesForTokens                = livenotes.ArtifactStatesForTokens
	BuildLiveNotesTranscript               = livenotes.BuildLiveNotesTranscript
	BuildLiveNotesVTT                      = livenotes.BuildLiveNotesVTT
	BuildMeetingArtifactViews              = livenotes.BuildMeetingArtifactViews
	ClaimArtifactJob                       = livenotes.ClaimArtifactJob
	CloseOpenLiveNoteFiles                 = livenotes.CloseOpenLiveNoteFiles
	CloseOpenLiveNoteScreenShare           = livenotes.CloseOpenLiveNoteScreenShare
	CloseOrphanedLiveNotes                 = livenotes.CloseOrphanedLiveNotes
	CloseStaleLiveNotes                    = livenotes.CloseStaleLiveNotes
	CountLiveNoteChat                      = livenotes.CountLiveNoteChat
	CountLiveNoteShots                     = livenotes.CountLiveNoteShots
	DedupeLiveNoteSegments                 = livenotes.DedupeLiveNoteSegments
	DeleteLiveNoteShot                     = livenotes.DeleteLiveNoteShot
	DeleteLiveNoteShotFile                 = livenotes.DeleteLiveNoteShotFile
	DeleteMeetingRecord                    = livenotes.DeleteMeetingRecord
	EndLiveNote                            = livenotes.EndLiveNote
	EnsureLiveNoteRecordingDir             = livenotes.EnsureLiveNoteRecordingDir
	EnsureMeetingDir                       = livenotes.EnsureMeetingDir
	FormatPlanKinds                        = livenotes.FormatPlanKinds
	GenerateLiveNotesMinutes               = livenotes.GenerateLiveNotesMinutes
	GenerateLiveNotesMinutesWithOptions    = livenotes.GenerateLiveNotesMinutesWithOptions
	GenerateLiveNotesTitle                 = livenotes.GenerateLiveNotesTitle
	GetLiveNote                            = livenotes.GetLiveNote
	GetMeetingRecord                       = livenotes.GetMeetingRecord
	HasLiveNoteDiarization                 = livenotes.HasLiveNoteDiarization
	HeartbeatArtifact                      = livenotes.HeartbeatArtifact
	IsPlaceholderMeetingTitle              = livenotes.IsPlaceholderMeetingTitle
	ListLiveNoteAudioChannels              = livenotes.ListLiveNoteAudioChannels
	ListLiveNoteChat                       = livenotes.ListLiveNoteChat
	ListLiveNoteFiles                      = livenotes.ListLiveNoteFiles
	ListLiveNoteScreenShares               = livenotes.ListLiveNoteScreenShares
	ListLiveNoteSegments                   = livenotes.ListLiveNoteSegments
	ListLiveNoteShots                      = livenotes.ListLiveNoteShots
	ListMeetingRecords                     = livenotes.ListMeetingRecords
	ListMeetingTokens                      = livenotes.ListMeetingTokens
	LiveNoteAudioChannelForSlug            = livenotes.LiveNoteAudioChannelForSlug
	LiveNoteAudioFileChannelSlug           = livenotes.LiveNoteAudioFileChannelSlug
	LiveNoteAudioFileIsSegment             = livenotes.LiveNoteAudioFileIsSegment
	LiveNoteAudioFiles                     = livenotes.LiveNoteAudioFiles
	LiveNoteChannelBaseAt                  = livenotes.LiveNoteChannelBaseAt
	LiveNoteChannelLabels                  = livenotes.LiveNoteChannelLabels
	LiveNoteChannelSpeaker                 = livenotes.LiveNoteChannelSpeaker
	LiveNoteChatPromptSection              = livenotes.LiveNoteChatPromptSection
	LiveNoteFileExcerpts                   = livenotes.LiveNoteFileExcerpts
	LiveNoteFilesPromptSection             = livenotes.LiveNoteFilesPromptSection
	LiveNoteFilesPromptSectionWithExcerpts = livenotes.LiveNoteFilesPromptSectionWithExcerpts
	LiveNoteGenerationRunning              = livenotes.LiveNoteGenerationRunning
	LiveNoteGlossaryPromptSection          = livenotes.LiveNoteGlossaryPromptSection
	LiveNotePreviousTodosPromptSection     = livenotes.LiveNotePreviousTodosPromptSection
	LiveNoteProjectID                      = livenotes.LiveNoteProjectID
	LiveNoteRecordingFileName              = livenotes.LiveNoteRecordingFileName
	LiveNoteScreenPromptSection            = livenotes.LiveNoteScreenPromptSection
	LiveNoteShotFile                       = livenotes.LiveNoteShotFile
	LiveNoteShotsPromptSection             = livenotes.LiveNoteShotsPromptSection
	LiveNoteSummarizing                    = livenotes.LiveNoteSummarizing
	LiveNoteT                              = livenotes.LiveNoteT
	LiveNoteUnknownSpeaker                 = livenotes.LiveNoteUnknownSpeaker
	LiveNotesPathsIn                       = livenotes.LiveNotesPathsIn
	LiveNotesSelfLabel                     = livenotes.LiveNotesSelfLabel
	LiveNotesSelfSpeaker                   = livenotes.LiveNotesSelfSpeaker
	LiveNotesTimelineBase                  = livenotes.LiveNotesTimelineBase
	LoadLiveNoteDiarization                = livenotes.LoadLiveNoteDiarization
	MeetingArtifactJobRunning              = livenotes.MeetingArtifactJobRunning
	MeetingDiarizeEnabled                  = livenotes.MeetingDiarizeEnabled
	MeetingDiarizeOn                       = livenotes.MeetingDiarizeOn
	MeetingDiarizeTarget                   = livenotes.MeetingDiarizeTarget
	MeetingDirName                         = livenotes.MeetingDirName
	MeetingDirPath                         = livenotes.MeetingDirPath
	MeetingShareEnabled                    = livenotes.MeetingShareEnabled
	MergeLiveNoteAudio                     = livenotes.MergeLiveNoteAudio
	MergeLiveNoteFileEvents                = livenotes.MergeLiveNoteFileEvents
	NormalizeArtifactState                 = livenotes.NormalizeArtifactState
	PlaceholderMeetingTitle                = livenotes.PlaceholderMeetingTitle
	PlanForInitialJob                      = livenotes.PlanForInitialJob
	PlanForInitialJobWithoutProofread      = livenotes.PlanForInitialJobWithoutProofread
	PlanRegeneration                       = livenotes.PlanRegeneration
	PreviousLiveNoteMinutes                = livenotes.PreviousLiveNoteMinutes
	PublicMeetingByToken                   = livenotes.PublicMeetingByToken
	PublicMeetingByTokenShared             = livenotes.PublicMeetingByTokenShared
	ReadLiveNoteArtifact                   = livenotes.ReadLiveNoteArtifact
	ReadLiveNoteArtifactWithName           = livenotes.ReadLiveNoteArtifactWithName
	RecordLiveNoteAudioChannels            = livenotes.RecordLiveNoteAudioChannels
	RecordLiveNoteFiles                    = livenotes.RecordLiveNoteFiles
	RelabelLiveNoteChannel                 = livenotes.RelabelLiveNoteChannel
	ReplaceLiveNoteSegments                = livenotes.ReplaceLiveNoteSegments
	ResetActiveArtifacts                   = livenotes.ResetActiveArtifacts
	ResetQueuedArtifacts                   = livenotes.ResetQueuedArtifacts
	ResetStaleArtifactJobs                 = livenotes.ResetStaleArtifactJobs
	ResetStaleLiveNoteGeneration           = livenotes.ResetStaleLiveNoteGeneration
	ReviseLiveNotesTranscript              = livenotes.ReviseLiveNotesTranscript
	SaveLiveNoteAudio                      = livenotes.SaveLiveNoteAudio
	SaveLiveNoteDiarization                = livenotes.SaveLiveNoteDiarization
	SaveLiveNoteShot                       = livenotes.SaveLiveNoteShot
	SealLiveNoteRecording                  = livenotes.SealLiveNoteRecording
	SetArtifactFailed                      = livenotes.SetArtifactFailed
	SetArtifactRunning                     = livenotes.SetArtifactRunning
	SetArtifactSucceeded                   = livenotes.SetArtifactSucceeded
	SetLiveNoteMinutes                     = livenotes.SetLiveNoteMinutes
	SetLiveNoteRevise                      = livenotes.SetLiveNoteRevise
	SetLiveNoteScreenSharer                = livenotes.SetLiveNoteScreenSharer
	SetMeetingDiarizeEnabled               = livenotes.SetMeetingDiarizeEnabled
	SetMeetingShareEnabled                 = livenotes.SetMeetingShareEnabled
	SetMeetingTitle                        = livenotes.SetMeetingTitle
	SortLiveNoteSegments                   = livenotes.SortLiveNoteSegments
	SplitLiveNoteAudio                     = livenotes.SplitLiveNoteAudio
	StartLiveNote                          = livenotes.StartLiveNote
	ValidLiveNoteRecordingID               = livenotes.ValidLiveNoteRecordingID
	ValidLiveNoteShotReason                = livenotes.ValidLiveNoteShotReason
	WriteLiveNoteChatFile                  = livenotes.WriteLiveNoteChatFile
	WriteLiveNotesMinutesFile              = livenotes.WriteLiveNotesMinutesFile
	WriteLiveNotesRawTranscript            = livenotes.WriteLiveNotesRawTranscript
	WriteLiveNotesRevisedTranscript        = livenotes.WriteLiveNotesRevisedTranscript
)

// liveNoteT is the private name the rest of this package calls it by.
var liveNoteT = livenotes.LiveNoteT

// Private helpers the rest of this package still calls by their old names
// (stt_enhance.go's doc-term extraction reuses livenotes' identifier matchers).
var (
	liveNoteDocIdentifier = livenotes.LiveNoteDocIdentifier
	liveNoteBacktickSpan  = livenotes.LiveNoteBacktickSpan
	liveNoteLooksLikeTerm = livenotes.LiveNoteLooksLikeTerm
	liveNoteIsTermLike    = livenotes.LiveNoteIsTermLike
)
