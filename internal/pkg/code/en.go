package code

import "github.com/cago-frame/cago/pkg/i18n"

func init() {
	i18n.Register("en", en)
}

var en = map[int]string{
	OperationFailed:  "operation failed",
	InvalidParameter: "invalid parameter",
	NotFound:         "not found",
	ServerError:      "internal server error",
	Unauthorized:     "unauthorized",
	Forbidden:        "forbidden",

	UserNotFound:        "user not found",
	UserBanned:          "user banned",
	OAuthExchangeFailed: "github oauth exchange failed",

	DeviceFlowAuthorizationPending: "user has not approved the device yet",
	DeviceFlowSlowDown:             "polling too fast, slow down",
	DeviceFlowExpiredToken:         "device authorization expired, restart login",
	DeviceFlowAccessDenied:         "user denied the authorization",
	DeviceFlowInvalidGrant:         "invalid device_code",
	DeviceFlowUserCodeInvalid:      "user_code malformed or not found",

	DeviceNotFound:            "device not found",
	DeviceRevoked:             "device revoked",
	RefreshTokenReplay:        "refresh token reuse detected; all device tokens revoked",
	RefreshTokenExpired:       "refresh token expired, please re-authorize",
	RefreshTokenInvalid:       "invalid refresh token, please re-authorize",
	DeviceListFailed:          "failed to list devices",
	DeviceIncompatibleRelease: "the device runs an incompatible release and cannot be upgraded remotely; run `agentred update` on that machine itself",

	RelayDaemonNotFound: "daemon is not registered to this account",
	RelayDaemonOffline:  "daemon is currently offline",
	RelayForwardFailed:  "daemon is online but relay forwarding failed",

	SyncResyncRequired:     "device offline too long, pull a full snapshot before syncing",
	SyncAvatarHashMismatch: "avatar content does not match the declared hash",
	SyncAvatarNotFound:     "avatar not found",
	SyncCursorUnknown:      "unknown sync cursor, pull a full snapshot before syncing",
	SyncVersionMismatch:    "sync versions differ; both sides must use the same version",

	PasskeyLimitReached:       "passkey limit reached, delete one before adding another",
	PasskeyChallengeInvalid:   "this passkey ceremony expired, start again",
	PasskeyVerificationFailed: "passkey verification failed",
	PasskeyAlreadyRegistered:  "this passkey is already registered",
	PasskeyNotFound:           "passkey not found",
	PasskeyOriginNotAllowed:   "this site is not an allowed origin for passkey sign-in",
	PasskeyCredentialUnknown:  "this passkey does not belong to any usable account",
	PasskeyCounterRollback:    "passkey signature counter went backwards, sign-in refused",

	AccountChannelUnavailable: "the realtime channel is unavailable, falling back to periodic sync",

	OrgKindNotWritable:            "this kind cannot be created or edited from the web",
	OrgObjectNotFound:             "object not found",
	OrgObjectDeleted:              "this object has been deleted",
	OrgSystemAgentImmutable:       "the built-in agent cannot be deleted or moved",
	OrgProjectParentCycle:         "the parent project cannot be the project itself or one of its descendants",
	OrgProjectMemberExists:        "this agent is already a member of the project",
	OrgProjectPathDesktopReadOnly: "a desktop's project path is not set through this endpoint",

	SessionImportMachineOffline: "this machine is offline, its local sessions cannot be read",
	SessionImportFailed:         "importing the local session failed",

	CredentialInvalid: "invalid token",

	PortForwardLinksUnavailable: "this deployment does not offer port forwarding right now",

	EngineProviderNotFound:      "provider not found",
	EngineBuiltinForbidden:      "builtin engine profiles cannot be created from the browser",
	EngineProfileDeviceNotFound: "the selected device is not an active device on this account",

	EngineOpenClawGatewayURLRequired:        "the OpenClaw gateway URL is required",
	EngineOpenClawGatewayURLInvalid:         "the OpenClaw gateway URL is not a valid URL",
	EngineOpenClawGatewayURLScheme:          "the OpenClaw gateway URL must start with ws:// or wss://",
	EngineOpenClawGatewayURLHost:            "the OpenClaw gateway URL must include a host",
	EngineOpenClawGatewayURLCredentials:     "the OpenClaw gateway URL cannot contain credentials, a query or a fragment; set the token separately",
	EngineOpenClawGatewayURLPlaintextRemote: "a non-local OpenClaw gateway must use wss://; ws:// is only allowed for loopback addresses",
	EngineOpenClawSessionModeInvalid:        "the only supported OpenClaw session mode is per-agentre-session",
	EngineOpenClawProviderModelNotAllowed:   "an OpenClaw engine profile is not bound to a provider or model; configure the model in OpenClaw",
	EngineOpenClawEnvNotAllowed:             "an OpenClaw engine profile does not take custom environment variables",
	EngineOpenClawReasoningEffortNotAllowed: "an OpenClaw engine profile does not take a reasoning effort",
	EngineOpenClawCLISettingsNotAllowed:     "an OpenClaw engine profile does not use sandbox, approval, permission mode, default model or model route settings",
	EngineOpenClawForeignConfigNotAllowed:   "an OpenClaw engine profile cannot carry Hermes or ACP settings",

	EngineProfileNotFound:                  "engine profile not found",
	EngineProfileAccountDefaultUndeletable: "the account default engine profile cannot be deleted; set another profile as the default first",

	EngineLeaseDeviceNotAllowed:    "only an agentred device can request a provider lease",
	EngineLeaseProviderUnreachable: "this device is not within the provider's reach",
	EngineLeaseNoCredential:        "the provider has no API key configured",
	EngineLeaseProviderDisabled:    "the provider is disabled and cannot be used for a turn",
	EngineProviderEnabledOnCreate:  "a provider cannot be enabled when it is created; create the provider, add a model, then enable it",

	DispatchEngineProfileRequired: "this member has no engine profile: neither the member, its departments nor the account set one",

	AdminSettingsInvalid: "the settings did not pass validation; fix the fields listed in the response",

	RegistrationClosed:    "this server is not accepting new sign-ups",
	EmailDomainNotAllowed: "this email address cannot sign up on this server",

	AdminSelf:   "you cannot perform this action on your own account",
	AdminTarget: "you cannot act on an administrator; revoke the administrator role first",

	AdminLastAdmin:              "at least one administrator must remain",
	AdminBannedTarget:           "a banned account cannot be made an administrator",
	AdminConfirmMismatch:        "the confirm email does not match this account's email",
	AdminCurrentSession:         "you cannot end the session you are currently using",
	AdminDeviceFilterTooWide:    "too many devices match; narrow it down by kind or version",
	AdminModelInvalid:           "some fields are invalid; check the ones marked",
	AdminModelExists:            "this model or series is already listed",
	AdminModelPriceExists:       "a price already takes effect on that day; correct it instead",
	AdminModelConflict:          "someone else just changed this entry; refresh and try again",
	AppShareDomainNotConfigured: "this server has not configured an app domain for sharing",
	AppShareNotFound:            "app share not found",
	AppShareAgentAckRequired:    "confirm that visitors may trigger agents before sharing this app",
	AppSharePasswordTooShort:    "share password must be at least 6 characters",
	AppShareContentTooLarge:     "shared web app content exceeds the 1 MiB limit",
	AppShareContentRequired:     "web app content is required to open sharing",
	AppShareInvalidExpiry:       "invalid share expiry; choose 1d, 7d, 30d, or forever",
	AppSharePasswordTooLong:     "share password must be at most 72 bytes",
	AppShareNotAllowed:          "this app does not allow sharing",

	PluginKeyExists:       "a plugin with this key is already installed; uninstall it first",
	PluginVersionConflict: "plugin settings were updated elsewhere; refresh and try again",
	PluginSourceExists:    "this market source is already configured",

	PluginSourceRefused:     "the source must be a public HTTPS address without credentials",
	PluginSourceUnavailable: "the plugin source is unavailable; check the address and version, then try again",
	PluginSourceTooLarge:    "the plugin exceeds the size or file count limit",
	PluginChecksumMismatch:  "the downloaded plugin does not match its checksum",
	PluginManifestInvalid:   "the plugin manifest or files are invalid",
	PluginPreviewStale:      "the plugin source changed before confirmation; review it again before installing",
	PluginStorageFull:       "this account has reached its plugin UI storage limit",

	AutomationInboxFull: "this automation already has too many pending triggers; try again later",

	AutomationWebhookUnavailable:   "this deployment cannot issue webhook addresses right now",
	AutomationWebhookDisabled:      "turn on the webhook trigger before asking for its address",
	AutomationWebhookSecretTooLong: "the signing secret is limited to 256 bytes",

	AutomationNameRequired:            "Automation name is required",
	AutomationNameDuplicated:          "Automation name is already used by another automation",
	AutomationAgentRequired:           "Select an agent for this automation",
	AutomationAgentNotFound:           "The selected agent is not in this account",
	AutomationPromptRequired:          "Prompt is required",
	AutomationExecutionDeviceRequired: "An automation needs an execution device: name one of this account's desktops",
	AutomationExecutionDeviceInvalid:  "The execution device must be an active desktop in this account",
	AutomationInvalidSchedule:         "The schedule is invalid or will never fire",
	AutomationInvalidTimezone:         "The timezone is not known",
	AutomationInvalidInterpreter:      "The data source interpreter is not supported",
	AutomationScriptRequired:          "An enabled data source needs a script",
	AutomationInvalidEnv:              "Environment variables need a key and must be a valid list",
	AutomationSecretValueRefused:      "Secret environment variable %s has a value; set secret values on the automation's execution device (in the Agentre desktop app), they never reach the server",
	AutomationSessionDeviceInvalid:    "The session device must be an active desktop or agentred in this account",
	AutomationProjectNotFound:         "The selected project is not in this account",
	AutomationEngineProfileNotFound:   "The selected engine profile is not in this account",
	AutomationProviderNotFound:        "The selected provider is not in this account",
	AutomationModelNotFound:           "The selected model is not in this provider",

	ReviewNothingToReview:       "there is nothing to review",
	ReviewNothingNew:            "there are no new changes since the previous round",
	ReviewNeedsContent:          "requesting changes requires a summary, attachment, comment, or a checklist item marked for changes",
	ReviewNeedsFixer:            "select a fix agent because this review has no origin session",
	ReviewNotOpen:               "this review is no longer open",
	ReviewNotReviewer:           "you are not the assigned reviewer for this review",
	ReviewNotApproved:           "this review must be approved before merging",
	ReviewSourceMoved:           "the source branch head moved after approval",
	ReviewWrongStatus:           "this action is not allowed in the current review status",
	ReviewAmbiguousID:           "the review short ID matches multiple reviews",
	ReviewNotFound:              "review not found",
	ReviewThreadNotDraft:        "only draft threads can be edited or deleted",
	ReviewThreadIsDraft:         "draft threads cannot be resolved before submission",
	ReviewNeedsReason:           "partial or skipped checklist items require a reason",
	ReviewTooMany:               "too many attachments or checklist items",
	ReviewTooLarge:              "content or attachment exceeds the size limit",
	ReviewMarksNotApproved:      "cannot approve while checklist items are marked for changes",
	ReviewStaleRound:            "a newer round has been delivered; view the latest round before approving",
	ReviewHasVerdict:            "cannot remove a reviewer who has already submitted a verdict this round",
	ReviewLastReviewer:          "at least one reviewer must remain",
	ReviewNoCode:                "reviews without code cannot be merged",
	ReviewAttachmentMissing:     "attachment %q has not been uploaded",
	ReviewCommentCannotWithdraw: "this comment cannot be withdrawn",

	ModelPriceInvalid: "this price cannot be saved; check the marked field",
}
