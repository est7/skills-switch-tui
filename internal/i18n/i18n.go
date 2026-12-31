package i18n

import (
	"fmt"
	"os"
	"strings"
)

type Language string

const (
	English Language = "en"
	Chinese Language = "zh"
)

type Key string

const (
	Ready                          Key = "ready"
	ProductSubtitle                Key = "product_subtitle"
	TabSkills                      Key = "tab_skills"
	TabMCP                         Key = "tab_mcp"
	TabCommands                    Key = "tab_commands"
	TabHooks                       Key = "tab_hooks"
	TabAgents                      Key = "tab_agents"
	TabOutputStyles                Key = "tab_output_styles"
	TabSystemPrompts               Key = "tab_system_prompts"
	TabPlugins                     Key = "tab_plugins"
	ProjectLabel                   Key = "project_label"
	UserLabel                      Key = "user_label"
	FilterAll                      Key = "filter_all"
	FilterEnabled                  Key = "filter_enabled"
	FilterIssues                   Key = "filter_issues"
	FilterArchive                  Key = "filter_archive"
	FilterSelected                 Key = "filter_selected"
	SearchPlaceholder              Key = "search_placeholder"
	SourceSkillHeader              Key = "source_skill_header"
	ResourceHeader                 Key = "resource_header"
	ScopeHeader                    Key = "scope_header"
	NoSkillsMatch                  Key = "no_skills_match"
	NoResourcesMatch               Key = "no_resources_match"
	MoreRows                       Key = "more_rows"
	RowsAbove                      Key = "rows_above"
	HelpNavigate                   Key = "help_navigate"
	HelpResource                   Key = "help_resource"
	HelpClient                     Key = "help_client"
	HelpToggle                     Key = "help_toggle"
	HelpToggleAll                  Key = "help_toggle_all"
	HelpExpand                     Key = "help_expand"
	HelpSearch                     Key = "help_search"
	HelpFilter                     Key = "help_filter"
	HelpUpdate                     Key = "help_update"
	HelpUpdateAll                  Key = "help_update_all"
	HelpBuild                      Key = "help_build"
	HelpScope                      Key = "help_scope"
	HelpLanguage                   Key = "help_language"
	HelpMore                       Key = "help_more"
	HelpQuit                       Key = "help_quit"
	TargetSelected                 Key = "target_selected"
	ScopeSelected                  Key = "scope_selected"
	NoMatchingSkills               Key = "no_matching_skills"
	IncompatibleSkill              Key = "incompatible_skill"
	UnavailableForClient           Key = "unavailable_for_client"
	CatalogCompatibility           Key = "catalog_compatibility"
	NoCompatibleSkills             Key = "no_compatible_skills"
	InspectProjectFailed           Key = "inspect_project_failed"
	ArchiveCannotEnable            Key = "archive_cannot_enable"
	ArchiveReferenceError          Key = "archive_reference_error"
	NoChangesApplied               Key = "no_changes_applied"
	EnabledSkills                  Key = "enabled_skills"
	DisabledSkills                 Key = "disabled_skills"
	EnabledSkillAllClients         Key = "enabled_skill_all_clients"
	DisabledSkillAllClients        Key = "disabled_skill_all_clients"
	EnabledSourceAllClients        Key = "enabled_source_all_clients"
	DisabledSourceAllClients       Key = "disabled_source_all_clients"
	SelectSkillForAllClients       Key = "select_skill_for_all_clients"
	AllClientsNotForPrompts        Key = "all_clients_not_for_prompts"
	EnabledMCPAllClients           Key = "enabled_mcp_all_clients"
	DisabledMCPAllClients          Key = "disabled_mcp_all_clients"
	NoCompatibleClients            Key = "no_compatible_clients"
	EnabledResource                Key = "enabled_resource"
	DisabledResource               Key = "disabled_resource"
	ResourceIncompatible           Key = "resource_incompatible"
	UpdatesUnavailable             Key = "updates_unavailable"
	NoSourceSelected               Key = "no_source_selected"
	VendorOnlyUpdate               Key = "vendor_only_update"
	UpdatingSource                 Key = "updating_source"
	UpdatingAllSources             Key = "updating_all_sources"
	UpdateFailed                   Key = "update_failed"
	UpdatePartial                  Key = "update_partial"
	UpdateReloadFailed             Key = "update_reload_failed"
	UpdatedSources                 Key = "updated_sources"
	NoSelection                    Key = "no_selection"
	LocalSource                    Key = "local_source"
	VendorBranch                   Key = "vendor_branch"
	SourceCheckoutMissing          Key = "source_checkout_missing"
	SourceDiscoveryFailed          Key = "source_discovery_failed"
	DiscoveryLabel                 Key = "discovery_label"
	ArchiveReference               Key = "archive_reference"
	TargetsLabel                   Key = "targets_label"
	ArchivedLabel                  Key = "archived_label"
	MetadataIssueLabel             Key = "metadata_issue_label"
	RootShort                      Key = "root_short"
	ResourcesFlag                  Key = "resources_flag"
	ProjectFlag                    Key = "project_flag"
	LanguageFlag                   Key = "language_flag"
	PrettyFlag                     Key = "pretty_flag"
	FieldsFlag                     Key = "fields_flag"
	LimitFlag                      Key = "limit_flag"
	OffsetFlag                     Key = "offset_flag"
	ConfirmDeleteFlag              Key = "confirm_delete_flag"
	VersionFlag                    Key = "version_flag"
	SchemaShort                    Key = "schema_short"
	ResolveShort                   Key = "resolve_short"
	SkillGuideCommandShort         Key = "skill_guide_command_short"
	SkillGuideListShort            Key = "skill_guide_list_short"
	SkillGuideShowShort            Key = "skill_guide_show_short"
	SkillGuideInstallShort         Key = "skill_guide_install_short"
	SkillGuideTextFlag             Key = "skill_guide_text_flag"
	SkillGuideDirFlag              Key = "skill_guide_dir_flag"
	SkillGuideDryRunFlag           Key = "skill_guide_dry_run_flag"
	ListShort                      Key = "list_short"
	EmitJSONFlag                   Key = "emit_json_flag"
	SkillHeader                    Key = "skill_header"
	NameHeader                     Key = "name_header"
	SourceHeader                   Key = "source_header"
	EnableShort                    Key = "enable_short"
	DisableShort                   Key = "disable_short"
	ClientFlag                     Key = "client_flag"
	SourceFlag                     Key = "source_flag"
	SelectExactlyOne               Key = "select_exactly_one"
	AtLeastOneClient               Key = "at_least_one_client"
	UnknownClient                  Key = "unknown_client"
	UnknownMCPServer               Key = "unknown_mcp_server"
	UnknownPromptGroup             Key = "unknown_prompt_group"
	SourceNoCompatibleSkills       Key = "source_no_compatible_skills"
	EnabledResult                  Key = "enabled_result"
	DisabledResult                 Key = "disabled_result"
	VersionShort                   Key = "version_short"
	TUIShort                       Key = "tui_short"
	InitShort                      Key = "init_short"
	InitializedResources           Key = "initialized_resources"
	ResourcesAlreadyReady          Key = "resources_already_ready"
	ShowShort                      Key = "show_short"
	StatusShort                    Key = "status_short"
	SourceCommandShort             Key = "source_command_short"
	SourceListShort                Key = "source_list_short"
	SourceAddShort                 Key = "source_add_short"
	SourceRemoveShort              Key = "source_remove_short"
	SourceRemoved                  Key = "source_removed"
	MCPCommandShort                Key = "mcp_command_short"
	MCPListShort                   Key = "mcp_list_short"
	MCPEnableShort                 Key = "mcp_enable_short"
	MCPDisableShort                Key = "mcp_disable_short"
	MCPScopeFlag                   Key = "mcp_scope_flag"
	MCPScopeSelected               Key = "mcp_scope_selected"
	ResourceScopeFlag              Key = "resource_scope_flag"
	ResourceScopeSelected          Key = "resource_scope_selected"
	MultiScopeResourceListShort    Key = "multi_scope_resource_list_short"
	MultiScopeResourceEnableShort  Key = "multi_scope_resource_enable_short"
	MultiScopeResourceDisableShort Key = "multi_scope_resource_disable_short"
	PromptCommandShort             Key = "prompt_command_short"
	PromptListShort                Key = "prompt_list_short"
	PromptEnableShort              Key = "prompt_enable_short"
	PromptDisableShort             Key = "prompt_disable_short"
	PromptBuildShort               Key = "prompt_build_short"
	BuiltPrompt                    Key = "built_prompt"
	BuildingPrompt                 Key = "building_prompt"
	PromptBuildFailed              Key = "prompt_build_failed"
	PromptBuildUnavailable         Key = "prompt_build_unavailable"
	CommandsCommandShort           Key = "commands_command_short"
	HooksCommandShort              Key = "hooks_command_short"
	AgentsCommandShort             Key = "agents_command_short"
	OutputStylesCommandShort       Key = "output_styles_command_short"
	ProjectResourceListShort       Key = "project_resource_list_short"
	ProjectResourceEnableShort     Key = "project_resource_enable_short"
	ProjectResourceDisableShort    Key = "project_resource_disable_short"
	UserResourceListShort          Key = "user_resource_list_short"
	UserResourceEnableShort        Key = "user_resource_enable_short"
	UserResourceDisableShort       Key = "user_resource_disable_short"
	PromptHeader                   Key = "prompt_header"
	FilesHeader                    Key = "files_header"
	PromptFileSummary              Key = "prompt_file_summary"
	UpdateShort                    Key = "update_short"
	DoctorShort                    Key = "doctor_short"
	IncludeArchiveFlag             Key = "include_archive_flag"
	NameFlag                       Key = "name_flag"
	BranchFlag                     Key = "branch_flag"
	SourceScopeFlag                Key = "source_scope_flag"
	SkillPathFlag                  Key = "skill_path_flag"
	SparseFlag                     Key = "sparse_flag"
	DiscoveryPriorityFlag          Key = "discovery_priority_flag"
	DryRunFlag                     Key = "dry_run_flag"
	SourceAdded                    Key = "source_added"
	SourceNameRequired             Key = "source_name_required"
	BranchHeader                   Key = "branch_header"
	CurrentHeader                  Key = "current_header"
	RemoteHeader                   Key = "remote_header"
	ChangedHeader                  Key = "changed_header"
	PathHeader                     Key = "path_header"
	SkillsHeader                   Key = "skills_header"
	KindHeader                     Key = "kind_header"
	DiscoveryHeader                Key = "discovery_header"
	ClientHeader                   Key = "client_header"
	StateHeader                    Key = "state_header"
	TargetHeader                   Key = "target_header"
	ReasonHeader                   Key = "reason_header"
	MigrateShort                   Key = "migrate_short"
	MigrateDryRunFlag              Key = "migrate_dry_run_flag"
	MigrateNothingToDo             Key = "migrate_nothing_to_do"
	MigrateSkipped                 Key = "migrate_skipped"
	MigrateMoved                   Key = "migrate_moved"
	MigrateFailed                  Key = "migrate_failed"
	MigrateRolledBack              Key = "migrate_rolled_back"
	MigrateRollbackFailed          Key = "migrate_rollback_failed"
	MigrateRelinkNotice            Key = "migrate_relink_notice"
	EnabledHeader                  Key = "enabled_header"
	DisabledHeader                 Key = "disabled_header"
	IssuesHeader                   Key = "issues_header"
	IncompatibleHeader             Key = "incompatible_header"
	DoctorHealthy                  Key = "doctor_healthy"
	DoctorFoundIssues              Key = "doctor_found_issues"
	UnknownSkill                   Key = "unknown_skill"
	UnknownSource                  Key = "unknown_source"
	ArchivedCannotCLIEnable        Key = "archived_cannot_cli_enable"
	SourceNotVendor                Key = "source_not_vendor"
	NoVendorSources                Key = "no_vendor_sources"
	ChangedYes                     Key = "changed_yes"
	ChangedNo                      Key = "changed_no"
	UpdatePrunedSummary            Key = "update_pruned_summary"
	UpdateRefreshedSummary         Key = "update_refreshed_summary"
	UpdatePruneFailed              Key = "update_prune_failed"
	PruneNoOrphans                 Key = "prune_no_orphans"
	PruneDryRunSummary             Key = "prune_dry_run_summary"
	UsageHeading                   Key = "usage_heading"
	AliasesHeading                 Key = "aliases_heading"
	ExamplesHeading                Key = "examples_heading"
	AvailableCommandsHeading       Key = "available_commands_heading"
	AdditionalCommandsHeading      Key = "additional_commands_heading"
	FlagsHeading                   Key = "flags_heading"
	GlobalFlagsHeading             Key = "global_flags_heading"
	AdditionalHelpHeading          Key = "additional_help_heading"
	MoreInformationHint            Key = "more_information_hint"
	HelpFlag                       Key = "help_flag"
	HelpCommandShort               Key = "help_command_short"
	HelpDelete                     Key = "help_delete"
	DeleteConfirmTitle             Key = "delete_confirm_title"
	DeleteConfirmSource            Key = "delete_confirm_source"
	DeleteConfirmSkill             Key = "delete_confirm_skill"
	DeleteConfirmHint              Key = "delete_confirm_hint"
	Deleting                       Key = "deleting"
	DeletedSource                  Key = "deleted_source"
	DeletedSkill                   Key = "deleted_skill"
	DeleteFailed                   Key = "delete_failed"
	DeleteReadOnlySkill            Key = "delete_read_only_skill"
	DeleteArchivedUnsupported      Key = "delete_archived_unsupported"
	DeleteUnavailable              Key = "delete_unavailable"
	DeleteConfirmMCP               Key = "delete_confirm_mcp"
	DeletedMCPServer               Key = "deleted_mcp_server"
	HelpAdd                        Key = "help_add"
	HelpDiscover                   Key = "help_discover"
	HelpErrors                     Key = "help_errors"
	DiscoverTitle                  Key = "discover_title"
	DiscoverClientHeader           Key = "discover_client_header"
	DiscoverScopeHeader            Key = "discover_scope_header"
	DiscoverNameHeader             Key = "discover_name_header"
	DiscoverPathHeader             Key = "discover_path_header"
	NothingUnmanaged               Key = "nothing_unmanaged"
	DiscoverHint                   Key = "discover_hint"
	DiscoverFailed                 Key = "discover_failed"
	DiscoverFound                  Key = "discover_found"
	AdoptConfirmTitle              Key = "adopt_confirm_title"
	AdoptConfirmPrompt             Key = "adopt_confirm_prompt"
	AdoptConfirmHint               Key = "adopt_confirm_hint"
	AdoptedStatus                  Key = "adopted_status"
	AdoptRefusedStatus             Key = "adopt_refused_status"
	AdoptFailedStatus              Key = "adopt_failed_status"
	AdoptStrandedStatus            Key = "adopt_stranded_status"
	ErrorPanelTitle                Key = "error_panel_title"
	ErrorPanelHint                 Key = "error_panel_hint"
	AddUnavailable                 Key = "add_unavailable"
	AddMenuTitle                   Key = "add_menu_title"
	AddMenuRepo                    Key = "add_menu_repo"
	AddMenuLocal                   Key = "add_menu_local"
	AddRepoTitle                   Key = "add_repo_title"
	AddRepoRequired                Key = "add_repo_required"
	AddRepoUnavailable             Key = "add_repo_unavailable"
	AddingRepo                     Key = "adding_repo"
	AddFailed                      Key = "add_failed"
	SourceAddedStatus              Key = "source_added_status"
	CreateSkillNameTitle           Key = "create_skill_name_title"
	CreateSkillNameInvalid         Key = "create_skill_name_invalid"
	CreateSkillDescTitle           Key = "create_skill_desc_title"
	AddMCPUnavailable              Key = "add_mcp_unavailable"
	MCPFormTitle                   Key = "mcp_form_title"
	MCPNamePromptTitle             Key = "mcp_name_prompt_title"
	MCPNameRequired                Key = "mcp_name_required"
	MCPServerExists                Key = "mcp_server_exists"
	MCPServersAdded                Key = "mcp_servers_added"
	MCPServerAdded                 Key = "mcp_server_added"
	MCPTransportAmbiguous          Key = "mcp_transport_ambiguous"
	DeleteNeedsConfirmation        Key = "delete_needs_confirmation"
	DeleteUnknownTarget            Key = "delete_unknown_target"
	DeleteVendorViaSourceRemove    Key = "delete_vendor_via_source_remove"
	SkillsCommandShort             Key = "skills_command_short"
	SkillsCreateShort              Key = "skills_create_short"
	SkillCreated                   Key = "skill_created"
	SkillsDeleteShort              Key = "skills_delete_short"
	SkillsPruneShort               Key = "skills_prune_short"
	SkillsDiscoverShort            Key = "skills_discover_short"
	SkillsDiscoverScopeFlag        Key = "skills_discover_scope_flag"
	SkillsAdoptShort               Key = "skills_adopt_short"
	SkillsAdoptScopeFlag           Key = "skills_adopt_scope_flag"
	SkillsAdoptGroupFlag           Key = "skills_adopt_group_flag"
	AdoptAdopted                   Key = "adopt_adopted"
	AdoptRefused                   Key = "adopt_refused"
	AdoptFailed                    Key = "adopt_failed"
	AdoptStranded                  Key = "adopt_stranded"
	MCPAddShort                    Key = "mcp_add_short"
	MCPImportShort                 Key = "mcp_import_short"
	MCPImportFileFlag              Key = "mcp_import_file_flag"
	MCPImportNameFlag              Key = "mcp_import_name_flag"
	MCPImportNameRequired          Key = "mcp_import_name_required"
	MCPRemoveShort                 Key = "mcp_remove_short"
	HooksAuditShort                Key = "hooks_audit_short"
	HooksAuditClientFlag           Key = "hooks_audit_client_flag"
	HooksRunShort                  Key = "hooks_run_short"
	HooksRunClientFlag             Key = "hooks_run_client_flag"
	ClientLacksUserHooks           Key = "client_lacks_user_hooks"
	ProjectNotDirectory            Key = "project_not_directory"
	HookEventHeader                Key = "hook_event_header"
	HookTypeHeader                 Key = "hook_type_header"
	HookOwnerHeader                Key = "hook_owner_header"
	HookTrustHeader                Key = "hook_trust_header"
	HookErrorHeader                Key = "hook_error_header"
	HookCodeHeader                 Key = "hook_code_header"
	HookMessageHeader              Key = "hook_message_header"
	HooksAuditNoHooks              Key = "hooks_audit_no_hooks"
	HooksAuditSourceErrors         Key = "hooks_audit_source_errors"
	HooksAuditDiagnostics          Key = "hooks_audit_diagnostics"
	HooksAuditSummary              Key = "hooks_audit_summary"
	HooksAuditIncomplete           Key = "hooks_audit_incomplete"
	HooksBundleShort               Key = "hooks_bundle_short"
	HooksBundleListShort           Key = "hooks_bundle_list_short"
	HooksBundleEnableShort         Key = "hooks_bundle_enable_short"
	HooksBundleDisableShort        Key = "hooks_bundle_disable_short"
	HooksBundleClientFlag          Key = "hooks_bundle_client_flag"
	HooksBundleRootLabel           Key = "hooks_bundle_root_label"
	HooksBundleEmpty               Key = "hooks_bundle_empty"
	HooksBundleHeader              Key = "hooks_bundle_header"
	DescriptionHeader              Key = "description_header"
	HooksBundleAlreadyEnabled      Key = "hooks_bundle_already_enabled"
	HooksBundleAlreadyDisabled     Key = "hooks_bundle_already_disabled"
	HooksBundleDisableShifts       Key = "hooks_bundle_disable_shifts"
	HooksBundleWarning             Key = "hooks_bundle_warning"
	HooksPolicyShort               Key = "hooks_policy_short"
	HooksPolicyShowShort           Key = "hooks_policy_show_short"
	HooksPolicySetShort            Key = "hooks_policy_set_short"
	HooksPolicyUnsetShort          Key = "hooks_policy_unset_short"
	HooksPolicyScopeFlag           Key = "hooks_policy_scope_flag"
	HooksPolicyEnabledFlag         Key = "hooks_policy_enabled_flag"
	HooksPolicyIncludeFlag         Key = "hooks_policy_include_flag"
	HooksPolicyExcludeFlag         Key = "hooks_policy_exclude_flag"
	HooksPolicyClearReposFlag      Key = "hooks_policy_clear_repos_flag"
	HooksPolicyTimeoutFlag         Key = "hooks_policy_timeout_flag"
	HooksPolicyFailModeFlag        Key = "hooks_policy_fail_mode_flag"
	HooksPolicyUnsetEnabledFlag    Key = "hooks_policy_unset_enabled_flag"
	HooksPolicyUnsetReposFlag      Key = "hooks_policy_unset_repos_flag"
	HooksPolicyUnsetTimeoutFlag    Key = "hooks_policy_unset_timeout_flag"
	HooksPolicyUnsetFailModeFlag   Key = "hooks_policy_unset_fail_mode_flag"
	HooksPolicyUnsetAllFlag        Key = "hooks_policy_unset_all_flag"
	HooksPolicyPathLabel           Key = "hooks_policy_path_label"
	HooksPolicyScopeLabel          Key = "hooks_policy_scope_label"
	HooksPolicyTopLevelLabel       Key = "hooks_policy_top_level_label"
	HooksPolicyOverridesLabel      Key = "hooks_policy_overrides_label"
	HooksPolicyEffectiveLabel      Key = "hooks_policy_effective_label"
	HooksPolicyNoneSet             Key = "hooks_policy_none_set"
	HooksPolicyUpdated             Key = "hooks_policy_updated"
	HooksPolicyUnchanged           Key = "hooks_policy_unchanged"
	HooksPolicyHandlerHeader       Key = "hooks_policy_handler_header"
	HooksPolicyAdapterHeader       Key = "hooks_policy_adapter_header"
	HooksPolicyReposHeader         Key = "hooks_policy_repos_header"
	HooksPolicyTimeoutHeader       Key = "hooks_policy_timeout_header"
	HooksPolicyFailModeHeader      Key = "hooks_policy_fail_mode_header"
	HooksPolicyFallbackNotice      Key = "hooks_policy_fallback_notice"
	HookScopeSelected              Key = "hook_scope_selected"
	HookBundlesLoadFailed          Key = "hook_bundles_load_failed"
	HookBundleHandlersLabel        Key = "hook_bundle_handlers_label"
	EnabledHookBundleAllClients    Key = "enabled_hook_bundle_all_clients"
	DisabledHookBundleAllClients   Key = "disabled_hook_bundle_all_clients"
	HooksBundleShiftsNotice        Key = "hooks_bundle_shifts_notice"
	HooksBundleWarningsNotice      Key = "hooks_bundle_warnings_notice"
	HooksBundleShiftDetail         Key = "hooks_bundle_shift_detail"
	NoticePanelTitle               Key = "notice_panel_title"
	PluginCommandShort             Key = "plugin_command_short"
	PluginListShort                Key = "plugin_list_short"
	PluginShowShort                Key = "plugin_show_short"
	PluginValidateShort            Key = "plugin_validate_short"
	PluginEnableShort              Key = "plugin_enable_short"
	PluginDisableShort             Key = "plugin_disable_short"
	PluginClientFlag               Key = "plugin_client_flag"
	PluginDryRunFlag               Key = "plugin_dry_run_flag"
	PluginHeader                   Key = "plugin_header"
	PluginItemsHeader              Key = "plugin_items_header"
	PluginRootLabel                Key = "plugin_root_label"
	PluginEmpty                    Key = "plugin_empty"
	PluginLoadFailed               Key = "plugin_load_failed"
	EnabledPluginAllClients        Key = "enabled_plugin_all_clients"
	DisabledPluginAllClients       Key = "disabled_plugin_all_clients"
	PluginAlreadyEnabled           Key = "plugin_already_enabled"
	PluginAlreadyDisabled          Key = "plugin_already_disabled"
	PluginDryRunEnable             Key = "plugin_dry_run_enable"
	PluginDryRunDisable            Key = "plugin_dry_run_disable"
	PluginValid                    Key = "plugin_valid"
	PluginSharedWithHeader         Key = "plugin_shared_with_header"
	PluginWarning                  Key = "plugin_warning"
	PluginDisableShifts            Key = "plugin_disable_shifts"
	SkillsTagCommandShort          Key = "skills_tag_command_short"
	SkillsTagListShort             Key = "skills_tag_list_short"
	SkillsTagShowShort             Key = "skills_tag_show_short"
	SkillsTagAddShort              Key = "skills_tag_add_short"
	SkillsTagRemoveShort           Key = "skills_tag_remove_short"
	TagHeader                      Key = "tag_header"
	TagsHeader                     Key = "tags_header"
	SkillsCountHeader              Key = "skills_count_header"
	SourcesCountHeader             Key = "sources_count_header"
	TagFilterFlag                  Key = "tag_filter_flag"
	TagToggleFlag                  Key = "tag_toggle_flag"
	TagSourceFlag                  Key = "tag_source_flag"
	TagSkillFlag                   Key = "tag_skill_flag"
	TagExcludeFlag                 Key = "tag_exclude_flag"
	TagRemoveSourceFlag            Key = "tag_remove_source_flag"
	TagRemoveSkillFlag             Key = "tag_remove_skill_flag"
	TagRemoveExcludeFlag           Key = "tag_remove_exclude_flag"
	TagDescriptionFlag             Key = "tag_description_flag"
	TagRemoveAllFlag               Key = "tag_remove_all_flag"
	TagSourcesLabel                Key = "tag_sources_label"
	TagExcludeLabel                Key = "tag_exclude_label"
	UnknownTag                     Key = "unknown_tag"
	TagEmpty                       Key = "tag_empty"
	TagNoResolvedSkills            Key = "tag_no_resolved_skills"
	TagNoCompatibleSkills          Key = "tag_no_compatible_skills"
	TagUpdated                     Key = "tag_updated"
	TagRemoved                     Key = "tag_removed"
	TagSkippedGlobalNote           Key = "tag_skipped_global_note"
	TagsLabel                      Key = "tags_label"
	HelpGroupMode                  Key = "help_group_mode"
	HelpEditTags                   Key = "help_edit_tags"
	GroupBySourceLabel             Key = "group_by_source_label"
	GroupByTagLabel                Key = "group_by_tag_label"
	GroupModeSelected              Key = "group_mode_selected"
	UntaggedGroupLabel             Key = "untagged_group_label"
	TagSkillHeader                 Key = "tag_skill_header"
	TagEditUnavailable             Key = "tag_edit_unavailable"
	TagEditArchivedUnsupported     Key = "tag_edit_archived_unsupported"
	TagEditSelectTitle             Key = "tag_edit_select_title"
	TagEditNewTitle                Key = "tag_edit_new_title"
	TagEditNewPlaceholder          Key = "tag_edit_new_placeholder"
	TagsSaved                      Key = "tags_saved"
	EnabledTagAllClients           Key = "enabled_tag_all_clients"
	DisabledTagAllClients          Key = "disabled_tag_all_clients"
	TagGroupMeta                   Key = "tag_group_meta"
)

type Translator struct {
	language Language
}

var messages = map[Language]map[Key]string{
	English: {
		Ready:                          "Ready",
		ProductSubtitle:                "project resources · user-global files",
		TabSkills:                      "Skills",
		TabMCP:                         "MCP",
		TabCommands:                    "Commands",
		TabHooks:                       "Hooks",
		TabAgents:                      "Agents",
		TabOutputStyles:                "Output Styles",
		TabSystemPrompts:               "System Prompts",
		TabPlugins:                     "Plugins",
		ProjectLabel:                   "project",
		UserLabel:                      "user",
		FilterAll:                      "all",
		FilterEnabled:                  "enabled",
		FilterIssues:                   "issues",
		FilterArchive:                  "archive",
		FilterSelected:                 "Filter: %s",
		SearchPlaceholder:              "filter sources and skills",
		SourceSkillHeader:              "NAME / SKILL",
		ResourceHeader:                 "RESOURCE",
		ScopeHeader:                    "SCOPE",
		NoSkillsMatch:                  "No skills match this view.",
		NoResourcesMatch:               "No resources match this view.",
		MoreRows:                       "↓ %d more",
		RowsAbove:                      "↑ %d above",
		HelpNavigate:                   "navigate",
		HelpResource:                   "resource",
		HelpClient:                     "client",
		HelpToggle:                     "toggle",
		HelpToggleAll:                  "all clients",
		HelpExpand:                     "expand",
		HelpSearch:                     "search",
		HelpFilter:                     "filter",
		HelpUpdate:                     "update",
		HelpUpdateAll:                  "update all",
		HelpBuild:                      "build prompt",
		HelpScope:                      "scope",
		HelpLanguage:                   "language",
		HelpMore:                       "more",
		HelpQuit:                       "quit",
		TargetSelected:                 "Target: %s",
		ScopeSelected:                  "Skill scope: %s",
		NoMatchingSkills:               "No matching skills",
		IncompatibleSkill:              "Incompatible skill",
		UnavailableForClient:           "%s is unavailable for %s: %s",
		CatalogCompatibility:           "catalog compatibility policy",
		NoCompatibleSkills:             "No compatible skills for %s",
		InspectProjectFailed:           "Could not inspect project state",
		ArchiveCannotEnable:            "Archived sources cannot be enabled",
		ArchiveReferenceError:          "%s is archived and reference-only",
		NoChangesApplied:               "No changes applied",
		EnabledSkills:                  "Enabled %d skill(s) for %s",
		DisabledSkills:                 "Disabled %d skill(s) for %s",
		EnabledSkillAllClients:         "Enabled %s for all %d compatible clients",
		DisabledSkillAllClients:        "Disabled %s for all %d compatible clients",
		EnabledSourceAllClients:        "Enabled %s across %d compatible projection(s)",
		DisabledSourceAllClients:       "Disabled %s across all clients (%d compatible projections)",
		SelectSkillForAllClients:       "Select a Skill or source to toggle all clients",
		AllClientsNotForPrompts:        "All-client toggle does not apply to system prompts",
		EnabledMCPAllClients:           "Enabled %s for all %d clients",
		DisabledMCPAllClients:          "Disabled %s for all %d clients",
		NoCompatibleClients:            "%s has no compatible clients",
		EnabledResource:                "Enabled %s for %s",
		DisabledResource:               "Disabled %s for %s",
		ResourceIncompatible:           "%s is unavailable for %s",
		UpdatesUnavailable:             "Source updates are unavailable",
		NoSourceSelected:               "No source selected",
		VendorOnlyUpdate:               "Only vendor sources can be updated",
		UpdatingSource:                 "Updating %s…",
		UpdatingAllSources:             "Updating all %d vendor sources…",
		UpdateFailed:                   "Update failed",
		UpdatePartial:                  "Updated %d source(s); some sources failed",
		UpdateReloadFailed:             "Updated sources, but catalog reload failed",
		UpdatedSources:                 "Updated %d source(s); %d changed",
		NoSelection:                    "No selection",
		LocalSource:                    "local",
		VendorBranch:                   "vendor · branch %s",
		SourceCheckoutMissing:          "checkout missing · run sources update",
		SourceDiscoveryFailed:          "scan failed · skills withheld",
		DiscoveryLabel:                 "discovery %s",
		ArchiveReference:               "archive · reference-only",
		TargetsLabel:                   "targets  %s",
		ArchivedLabel:                  "archived",
		MetadataIssueLabel:             "metadata issue",
		RootShort:                      "Manage project resources and user-global agent files",
		ResourcesFlag:                  "agent resources root (default ~/.agents/resources)",
		ProjectFlag:                    "project directory (default current directory)",
		LanguageFlag:                   "interface language: auto, en, or zh",
		PrettyFlag:                     "emit plain human-readable text even off a TTY",
		FieldsFlag:                     "comma-separated JSON fields to project on data (or each list item)",
		LimitFlag:                      "maximum number of items to return (0 for unlimited)",
		OffsetFlag:                     "number of items to skip before returning results",
		ConfirmDeleteFlag:              "confirm irreversible SSOT deletion by repeating the exact target id",
		VersionFlag:                    "print version information",
		SchemaShort:                    "Print offline machine-readable CLI schema and error exit-code map",
		ResolveShort:                   "Resolve a skill, resource ID, short name, or filesystem path to its authoritative source",
		SkillGuideCommandShort:         "Read and install the embedded AgentRig operator skill",
		SkillGuideListShort:            "List embedded guide topics shipped inside the rig binary",
		SkillGuideShowShort:            "Print one embedded guide topic as markdown (or the topic index without a topic)",
		SkillGuideInstallShort:         "Install the thin rig SKILL.md stub to <dir>/rig/SKILL.md",
		SkillGuideTextFlag:             "emit raw markdown",
		SkillGuideDirFlag:              "skills directory (default ~/.agents/resources/skills/local/shared when it exists, else ~/.agents/skills)",
		SkillGuideDryRunFlag:           "preview what would be written without touching disk",
		ListShort:                      "List catalog skills and projection state",
		EmitJSONFlag:                   "emit JSON",
		SkillHeader:                    "SKILL",
		NameHeader:                     "NAME",
		SourceHeader:                   "SOURCE",
		EnableShort:                    "Enable a skill, source, or tag in one projection scope",
		DisableShort:                   "Disable a skill, source, or tag in one projection scope",
		ClientFlag:                     "registered target client (repeatable)",
		SourceFlag:                     "operate on every compatible skill in a source",
		SelectExactlyOne:               "select exactly one skill-id, --source, or --tag",
		AtLeastOneClient:               "at least one --client is required",
		UnknownClient:                  "unknown client %q",
		UnknownMCPServer:               "unknown MCP server %q",
		UnknownPromptGroup:             "unknown system prompt group %q",
		SourceNoCompatibleSkills:       "source %s has no skills compatible with %s",
		EnabledResult:                  "enabled %d skill(s) for %s\n",
		DisabledResult:                 "disabled %d skill(s) for %s\n",
		VersionShort:                   "Print version information",
		TUIShort:                       "Open the interactive terminal UI",
		InitShort:                      "Initialize agent resources directory layout",
		InitializedResources:           "initialized %s\n",
		ResourcesAlreadyReady:          "%s is ready\n",
		ShowShort:                      "Show one skill and its project projections",
		StatusShort:                    "Summarize project projection state by client",
		SourceCommandShort:             "Manage catalog source repositories",
		SourceListShort:                "List catalog sources",
		SourceAddShort:                 "Add a vendor repository as a git submodule",
		SourceRemoveShort:              "Remove a clean vendor submodule and its catalog policy",
		SourceRemoved:                  "removed source %s\n",
		MCPCommandShort:                "Manage project and user-global MCP servers",
		MCPListShort:                   "List MCP servers and projection state",
		MCPEnableShort:                 "Enable an MCP server in one projection scope",
		MCPDisableShort:                "Disable an MCP server in one projection scope",
		MCPScopeFlag:                   "projection scope: project or global",
		MCPScopeSelected:               "MCP scope: %s",
		ResourceScopeFlag:              "projection scope: project or global",
		ResourceScopeSelected:          "%[1]s scope: %[2]s",
		MultiScopeResourceListShort:    "List resources and client state in one projection scope",
		MultiScopeResourceEnableShort:  "Enable a resource in one projection scope for selected clients",
		MultiScopeResourceDisableShort: "Disable a resource in one projection scope for selected clients",
		PromptCommandShort:             "Manage user-global system prompt files",
		PromptListShort:                "List system prompt groups and user-global state",
		PromptEnableShort:              "Enable a system prompt group for its user-global client",
		PromptDisableShort:             "Disable a system prompt group for its user-global client",
		PromptBuildShort:               "Build a generated system prompt from its source files",
		BuiltPrompt:                    "Built %s at %s (%d bytes, changed: %t)",
		BuildingPrompt:                 "Building %s…",
		PromptBuildFailed:              "Prompt build failed",
		PromptBuildUnavailable:         "%s uses tree projection and does not need a build",
		CommandsCommandShort:           "Manage project and user-global command files",
		HooksCommandShort:              "Manage project hook files, hook bundles, policy, and audit",
		AgentsCommandShort:             "Manage user-global and project agent files",
		OutputStylesCommandShort:       "Manage user-global output style files",
		ProjectResourceListShort:       "List project resources and client state",
		ProjectResourceEnableShort:     "Enable a project resource for selected clients",
		ProjectResourceDisableShort:    "Disable a project resource for selected clients",
		UserResourceListShort:          "List user-global resources and client state",
		UserResourceEnableShort:        "Enable a user-global resource for selected clients",
		UserResourceDisableShort:       "Disable a user-global resource for selected clients",
		PromptHeader:                   "PROMPT",
		FilesHeader:                    "FILES",
		PromptFileSummary:              "%d Markdown file(s) · %s",
		UpdateShort:                    "Update vendor sources from their tracked branches",
		DoctorShort:                    "Check project resources and user-global agent files",
		IncludeArchiveFlag:             "include archived sources",
		NameFlag:                       "source name",
		BranchFlag:                     "tracked branch",
		SourceScopeFlag:                "restrict the entire source to one registered client",
		SkillPathFlag:                  "authoritative Skill directory path (repeatable)",
		SparseFlag:                     "additional sparse-checkout path (repeatable)",
		DiscoveryPriorityFlag:          "source discovery strategy priority (repeatable)",
		DryRunFlag:                     "inspect updates without changing submodules",
		SourceAdded:                    "added source %s\n",
		SourceNameRequired:             "source name is required (could not derive it from the URL); pass --name",
		BranchHeader:                   "BRANCH",
		CurrentHeader:                  "CURRENT",
		RemoteHeader:                   "REMOTE",
		ChangedHeader:                  "CHANGED",
		PathHeader:                     "PATH",
		SkillsHeader:                   "SKILLS",
		KindHeader:                     "KIND",
		DiscoveryHeader:                "DISCOVERY",
		ClientHeader:                   "CLIENT",
		StateHeader:                    "STATE",
		TargetHeader:                   "TARGET",
		ReasonHeader:                   "REASON",
		MigrateShort:                   "Move vendor checkouts registered under a bare repository name under their owner",
		MigrateDryRunFlag:              "report the planned moves without changing anything",
		MigrateNothingToDo:             "every vendor source is already owner-qualified\n",
		MigrateSkipped:                 "skipped",
		MigrateMoved:                   "moved",
		MigrateFailed:                  "failed, left in place",
		MigrateRolledBack:              "moved back",
		MigrateRollbackFailed:          "LEFT MID-MOVE, restore failed",
		MigrateRelinkNotice:            "projections in other projects still point at the old paths; re-enable those skills there\n",
		EnabledHeader:                  "ENABLED",
		DisabledHeader:                 "DISABLED",
		IssuesHeader:                   "ISSUES",
		IncompatibleHeader:             "INCOMPATIBLE",
		DoctorHealthy:                  "healthy",
		DoctorFoundIssues:              "doctor found %d projection issue(s)",
		UnknownSkill:                   "unknown skill %q",
		UnknownSource:                  "unknown source %q",
		ArchivedCannotCLIEnable:        "archived source %s is reference-only and cannot be enabled",
		SourceNotVendor:                "source %s is not an updateable vendor source",
		NoVendorSources:                "no vendor sources selected",
		UpdatePrunedSummary:            "removed %d orphaned projection(s) whose skill left the source:",
		UpdateRefreshedSummary:         "refreshed %d managed copy projection(s) after source update:",
		UpdatePruneFailed:              "some orphaned projections could not be removed: %v",
		PruneNoOrphans:                 "no orphaned projections found",
		PruneDryRunSummary:             "%d orphaned projection(s) would be removed; re-run with --yes:",
		ChangedYes:                     "yes",
		ChangedNo:                      "no",
		UsageHeading:                   "Usage",
		AliasesHeading:                 "Aliases",
		ExamplesHeading:                "Examples",
		AvailableCommandsHeading:       "Available Commands",
		AdditionalCommandsHeading:      "Additional Commands",
		FlagsHeading:                   "Flags",
		GlobalFlagsHeading:             "Global Flags",
		AdditionalHelpHeading:          "Additional help topics",
		MoreInformationHint:            "Use \"%s [command] --help\" for more information about a command.",
		HelpFlag:                       "help for this command",
		HelpCommandShort:               "Help about any command",
		HelpDelete:                     "delete",
		DeleteConfirmTitle:             "Confirm deletion",
		DeleteConfirmSource:            "Remove source %s and all %d skills from disk. This cannot be undone.",
		DeleteConfirmSkill:             "Remove skill %s from disk. This cannot be undone.",
		DeleteConfirmHint:              "[y] delete   [n/esc] cancel",
		Deleting:                       "Deleting %s…",
		DeletedSource:                  "Removed source %s",
		DeletedSkill:                   "Removed skill %s",
		DeleteFailed:                   "Deletion failed",
		DeleteReadOnlySkill:            "Read-only source: delete the whole source or disable the skill; individual skills cannot be removed",
		DeleteArchivedUnsupported:      "Archived references cannot be deleted here",
		DeleteUnavailable:              "Deletion is only available for skill sources",
		DeleteConfirmMCP:               "Remove MCP server %s from the catalog. This cannot be undone.",
		DeletedMCPServer:               "Removed MCP server %s",
		HelpAdd:                        "new",
		HelpDiscover:                   "discover",
		HelpErrors:                     "error details",
		DiscoverTitle:                  "Unmanaged Skills",
		DiscoverClientHeader:           "CLIENT",
		DiscoverScopeHeader:            "SCOPE",
		DiscoverNameHeader:             "NAME",
		DiscoverPathHeader:             "PATH",
		NothingUnmanaged:               "No unmanaged Skills found.",
		DiscoverHint:                   "[enter/space] adopt   [esc/o] close",
		DiscoverFailed:                 "Could not discover unmanaged Skills",
		DiscoverFound:                  "Found %d unmanaged Skill(s)",
		AdoptConfirmTitle:              "Confirm adoption",
		AdoptConfirmPrompt:             "Adopt %s as %s?",
		AdoptConfirmHint:               "[y] adopt   [n/esc] cancel",
		AdoptedStatus:                  "Adopted %s",
		AdoptRefusedStatus:             "Refused %s: %s",
		AdoptFailedStatus:              "Failed to adopt %s: %s",
		AdoptStrandedStatus:            "Adoption stranded for %s: %s",
		ErrorPanelTitle:                "Error details",
		ErrorPanelHint:                 "[e/esc] close",
		AddMCPUnavailable:              "Adding servers is only available on the MCP tab",
		AddUnavailable:                 "adding is available on the Skills and MCP tabs",
		AddMenuTitle:                   "Add to the Skills catalog",
		AddMenuRepo:                    "Add a remote repo source",
		AddMenuLocal:                   "Create a local Skill",
		AddRepoTitle:                   "Repository URL (GitHub or GitLab)",
		AddRepoRequired:                "a repository URL is required",
		AddRepoUnavailable:             "adding a remote source is unavailable here",
		AddingRepo:                     "adding source %s…",
		AddFailed:                      "add failed",
		SourceAddedStatus:              "added source %s",
		CreateSkillNameTitle:           "Skill name",
		CreateSkillNameInvalid:         "use letters, digits, dot, dash, or underscore",
		CreateSkillDescTitle:           "Description (optional)",
		MCPFormTitle:                   "Paste MCP JSON",
		MCPNamePromptTitle:             "Server name for the pasted object",
		MCPNameRequired:                "server name is required",
		MCPServerExists:                "MCP server already exists: %s",
		MCPServersAdded:                "added %d MCP servers",
		MCPServerAdded:                 "Added MCP server %s",
		MCPTransportAmbiguous:          "cannot infer transport; pass --command for stdio or --url for http",
		DeleteNeedsConfirmation:        "%s will be permanently deleted from disk; re-run with --confirm %[1]s",
		DeleteUnknownTarget:            "unknown Skill or source: %s",
		DeleteVendorViaSourceRemove:    "%s is a vendor source; use `sources remove` instead",
		SkillsCommandShort:             "List, adopt, show, enable, disable, create, or delete catalog skills",
		SkillsCreateShort:              "Scaffold a new local Skill skeleton",
		SkillCreated:                   "created local Skill at %s",
		SkillsDeleteShort:              "Delete a local Skill or group directory from the resource SSOT",
		SkillsPruneShort:               "Remove projections whose Skill left its source",
		SkillsDiscoverShort:            "Discover unmanaged Skills in registered client target directories",
		SkillsDiscoverScopeFlag:        "discovery scope: project, global, or all",
		SkillsAdoptShort:               "Adopt unmanaged Skills into the local catalog",
		SkillsAdoptScopeFlag:           "local scope: shared or a registered client id",
		SkillsAdoptGroupFlag:           "group directory (default: a standalone group named after the Skill)",
		AdoptAdopted:                   "adopted",
		AdoptRefused:                   "refused",
		AdoptFailed:                    "failed",
		AdoptStranded:                  "stranded",
		MCPAddShort:                    "Register a new MCP server in the catalog",
		MCPImportShort:                 "Add MCP servers from a pasted JSON definition",
		MCPImportFileFlag:              "read the JSON definition from a file",
		MCPImportNameFlag:              "server name for a bare (unkeyed) object",
		MCPImportNameRequired:          "a bare MCP object needs --name",
		MCPRemoveShort:                 "Remove an MCP server from the catalog",
		HooksAuditShort:                "Audit every hook each client can run, read-only",
		HooksAuditClientFlag:           "client to audit (repeatable; default every client with a user hook adapter)",
		HooksRunShort:                  "Run a hook bundle handler under policy.yaml (the command native hook config calls)",
		HooksRunClientFlag:             "client whose native hook calls this command",
		ClientLacksUserHooks:           "client %s has no user hook adapter",
		ProjectNotDirectory:            "project %s is not a directory",
		HookEventHeader:                "EVENT",
		HookTypeHeader:                 "TYPE",
		HookOwnerHeader:                "OWNER",
		HookTrustHeader:                "TRUST",
		HookErrorHeader:                "ERROR",
		HookCodeHeader:                 "CODE",
		HookMessageHeader:              "MESSAGE",
		HooksAuditNoHooks:              "no hooks",
		HooksAuditSourceErrors:         "Source errors",
		HooksAuditDiagnostics:          "Diagnostics",
		HooksAuditSummary:              "%d hook(s): %d enabled, %d disabled, %d gated, %d unknown",
		HooksAuditIncomplete:           "Incomplete: %d source(s) could not be read; hooks they declare are missing above",
		HooksBundleShort:               "Manage user-global hook bundles",
		HooksBundleListShort:           "List hook bundles and their client projection state",
		HooksBundleEnableShort:         "Install a user-global hook bundle into selected or all compatible clients",
		HooksBundleDisableShort:        "Remove a user-global hook bundle from selected or all compatible clients",
		HooksBundleClientFlag:          "target client with a user hook adapter (repeatable; default every compatible client)",
		HooksBundleRootLabel:           "Bundles: %s",
		HooksBundleEmpty:               "no hook bundles",
		HooksBundleHeader:              "BUNDLE",
		DescriptionHeader:              "DESCRIPTION",
		HooksBundleAlreadyEnabled:      "%s is already enabled for %s",
		HooksBundleAlreadyDisabled:     "%s is already disabled for %s",
		HooksBundleDisableShifts:       "Removing this bundle shifts %d Codex hook group index(es); Codex approvals at the shifted indices will need re-review:",
		HooksBundleWarning:             "Warning: %s",
		HooksPolicyShort:               "Show or edit runtime hook policy (policy.yaml) without rewriting client configs",
		HooksPolicyShowShort:           "Show hook policy rules and effective settings",
		HooksPolicySetShort:            "Set runtime hook policy fields in policy.yaml",
		HooksPolicyUnsetShort:          "Unset runtime hook policy fields in policy.yaml",
		HooksPolicyScopeFlag:           "policy override scope: <bundle> or <bundle>/<handler> (default top-level)",
		HooksPolicyEnabledFlag:         "enable or disable handlers: true or false",
		HooksPolicyIncludeFlag:         "absolute repository path or glob to include (repeatable)",
		HooksPolicyExcludeFlag:         "absolute repository path or glob to exclude (repeatable)",
		HooksPolicyClearReposFlag:      "clear repository scope (unscoped; overrides inherited repos when --scope is set)",
		HooksPolicyTimeoutFlag:         "policy timeout as a duration (e.g. 20s) or integer seconds",
		HooksPolicyFailModeFlag:        "infrastructure failure behavior: open or closed",
		HooksPolicyUnsetEnabledFlag:    "unset enabled",
		HooksPolicyUnsetReposFlag:      "unset repos",
		HooksPolicyUnsetTimeoutFlag:    "unset timeout",
		HooksPolicyUnsetFailModeFlag:   "unset failMode",
		HooksPolicyUnsetAllFlag:        "unset all fields in the selected scope",
		HooksPolicyPathLabel:           "Policy: %s",
		HooksPolicyScopeLabel:          "Scope: %s",
		HooksPolicyTopLevelLabel:       "Defaults",
		HooksPolicyOverridesLabel:      "Overrides",
		HooksPolicyEffectiveLabel:      "Effective",
		HooksPolicyNoneSet:             "(none)",
		HooksPolicyUpdated:             "Updated hook policy at %s",
		HooksPolicyUnchanged:           "Hook policy unchanged at %s",
		HooksPolicyHandlerHeader:       "HANDLER",
		HooksPolicyAdapterHeader:       "ADAPTER",
		HooksPolicyReposHeader:         "REPOS",
		HooksPolicyTimeoutHeader:       "TIMEOUT",
		HooksPolicyFailModeHeader:      "FAIL MODE",
		HooksPolicyFallbackNotice:      "Warning: %s on %s %s: %s; runner applies fallback %s",
		HookScopeSelected:              "Hook scope: %s",
		HookBundlesLoadFailed:          "Could not load hook bundles",
		HookBundleHandlersLabel:        "Handlers  %s",
		EnabledHookBundleAllClients:    "Enabled %s for all %d compatible clients",
		DisabledHookBundleAllClients:   "Disabled %s for all %d compatible clients",
		HooksBundleShiftsNotice:        "%d Codex index shift(s) need re-approval",
		HooksBundleWarningsNotice:      "%d cleanup warning(s)",
		HooksBundleShiftDetail:         "Codex index shift (re-approve trust): %s",
		NoticePanelTitle:               "Notices",
		PluginCommandShort:             "Manage composite plugins across skills, MCP, hooks, and file resources",
		PluginListShort:                "List composite plugins and client state",
		PluginShowShort:                "Inspect one composite plugin, its resources, and per-client status",
		PluginValidateShort:            "Validate one or all composite plugin manifests and SSOT references",
		PluginEnableShort:              "Atomically enable a composite plugin across selected or compatible clients",
		PluginDisableShort:             "Atomically disable a composite plugin across selected or compatible clients",
		PluginClientFlag:               "target client (repeatable; default every compatible client)",
		PluginDryRunFlag:               "preflight and print planned changes without modifying disk",
		PluginHeader:                   "PLUGIN",
		PluginItemsHeader:              "ITEMS",
		PluginRootLabel:                "Plugins: %s",
		PluginEmpty:                    "no plugins",
		PluginLoadFailed:               "Could not load plugins",
		EnabledPluginAllClients:        "Enabled %s for all %d compatible clients",
		DisabledPluginAllClients:       "Disabled %s for all %d compatible clients",
		PluginAlreadyEnabled:           "%s is already enabled for %s",
		PluginAlreadyDisabled:          "%s is already disabled for %s",
		PluginDryRunEnable:             "Would enable %s for %s",
		PluginDryRunDisable:            "Would disable %s for %s",
		PluginValid:                    "valid",
		PluginSharedWithHeader:         "Shared with",
		PluginWarning:                  "Warning: %s",
		PluginDisableShifts:            "Disabling this plugin shifts %d Codex hook group index(es); Codex approvals at the shifted indices will need re-review:",
		SkillsTagCommandShort:          "Organize skills into reusable domain tag groups",
		SkillsTagListShort:             "List configured skill tags and their member counts",
		SkillsTagShowShort:             "Show one tag group and its resolved skills",
		SkillsTagAddShort:              "Create or add sources, skills, exclusions, or description to a tag",
		SkillsTagRemoveShort:           "Remove sources, skills, exclusions, or an entire tag",
		TagHeader:                      "TAG",
		TagsHeader:                     "TAGS",
		SkillsCountHeader:              "SKILLS",
		SourcesCountHeader:             "SOURCES",
		TagFilterFlag:                  "filter by tag (repeatable; all specified tags must match)",
		TagToggleFlag:                  "operate on every compatible skill in a tag group",
		TagSourceFlag:                  "source ID to include (repeatable)",
		TagSkillFlag:                   "skill ID to include (repeatable)",
		TagExcludeFlag:                 "skill ID to exclude from source inheritance (repeatable)",
		TagRemoveSourceFlag:            "source ID to remove (repeatable)",
		TagRemoveSkillFlag:             "skill ID to remove (repeatable)",
		TagRemoveExcludeFlag:           "skill ID to remove from exclusions (repeatable)",
		TagDescriptionFlag:             "tag description shown to humans and agents",
		TagRemoveAllFlag:               "remove the entire tag",
		TagSourcesLabel:                "sources: %s",
		TagExcludeLabel:                "exclude: %s",
		UnknownTag:                     "unknown tag %q",
		TagEmpty:                       "no tags configured",
		TagNoResolvedSkills:            "tag %q has no resolved skills",
		TagNoCompatibleSkills:          "tag %s has no compatible skills for %s",
		TagUpdated:                     "Updated tag #%s (%d skill(s))",
		TagRemoved:                     "Removed tag #%s",
		TagSkippedGlobalNote:           "skipped %d skill(s) already active globally",
		TagsLabel:                      "Tags  %s",
		HelpGroupMode:                  "by source/tag",
		HelpEditTags:                   "edit tags",
		GroupBySourceLabel:             "source",
		GroupByTagLabel:                "tag",
		GroupModeSelected:              "Grouped by %s",
		UntaggedGroupLabel:             "untagged",
		TagSkillHeader:                 "TAG / SKILL",
		TagEditUnavailable:             "Tag editing is available on a Skill or source row",
		TagEditArchivedUnsupported:     "Archived skills and sources cannot be tagged",
		TagEditSelectTitle:             "Tags for %s",
		TagEditNewTitle:                "Add new tags (comma-separated, optional)",
		TagEditNewPlaceholder:          "e.g. ui, writing, video-edit",
		TagsSaved:                      "Updated tags for %s",
		EnabledTagAllClients:           "Enabled #%[1]s for all %[2]d compatible projections",
		DisabledTagAllClients:          "Disabled #%[1]s across all clients (%[2]d compatible projections)",
		TagGroupMeta:                   "%d skill(s) · %d source(s)",
	},
	Chinese: {
		Ready:                          "就绪",
		ProductSubtitle:                "项目资源 · 用户级 Agent 文件",
		TabSkills:                      "Skills",
		TabMCP:                         "MCP",
		TabCommands:                    "命令",
		TabHooks:                       "Hooks",
		TabAgents:                      "Agents",
		TabOutputStyles:                "输出样式",
		TabSystemPrompts:               "系统提示词",
		TabPlugins:                     "插件",
		ProjectLabel:                   "项目",
		UserLabel:                      "用户",
		FilterAll:                      "全部",
		FilterEnabled:                  "已启用",
		FilterIssues:                   "问题",
		FilterArchive:                  "归档",
		FilterSelected:                 "筛选：%s",
		SearchPlaceholder:              "筛选来源与 Skills",
		SourceSkillHeader:              "名称 / SKILL",
		ResourceHeader:                 "资源",
		ScopeHeader:                    "作用域",
		NoSkillsMatch:                  "当前视图没有匹配的 Skills。",
		NoResourcesMatch:               "当前视图没有匹配的资源。",
		MoreRows:                       "↓ 还有 %d 项",
		RowsAbove:                      "↑ 上方 %d 项",
		HelpNavigate:                   "导航",
		HelpResource:                   "资源",
		HelpClient:                     "客户端",
		HelpToggle:                     "开关",
		HelpToggleAll:                  "全部客户端",
		HelpExpand:                     "展开",
		HelpSearch:                     "搜索",
		HelpFilter:                     "筛选",
		HelpUpdate:                     "更新",
		HelpUpdateAll:                  "全部更新",
		HelpBuild:                      "构建提示词",
		HelpScope:                      "作用域",
		HelpLanguage:                   "语言",
		HelpMore:                       "更多",
		HelpQuit:                       "退出",
		TargetSelected:                 "目标：%s",
		ScopeSelected:                  "Skill 作用域：%s",
		NoMatchingSkills:               "没有匹配的 Skills",
		IncompatibleSkill:              "Skill 不兼容",
		UnavailableForClient:           "%s 不适用于 %s：%s",
		CatalogCompatibility:           "目录兼容性策略",
		NoCompatibleSkills:             "%s 没有兼容的 Skills",
		InspectProjectFailed:           "无法检查项目状态",
		ArchiveCannotEnable:            "归档来源不能启用",
		ArchiveReferenceError:          "%s 已归档，仅供参考",
		NoChangesApplied:               "未应用任何变更",
		EnabledSkills:                  "已启用 %d 个 Skill（%s）",
		DisabledSkills:                 "已停用 %d 个 Skill（%s）",
		EnabledSkillAllClients:         "已在全部 %[2]d 个兼容客户端启用 %[1]s",
		DisabledSkillAllClients:        "已在全部 %[2]d 个兼容客户端停用 %[1]s",
		EnabledSourceAllClients:        "已为 %[1]s 启用全部 %[2]d 个兼容投影",
		DisabledSourceAllClients:       "已在全部客户端停用 %[1]s（%[2]d 个兼容投影）",
		SelectSkillForAllClients:       "请选择一个 Skill 或来源，再切换全部客户端",
		AllClientsNotForPrompts:        "全部客户端切换不适用于系统提示词",
		EnabledMCPAllClients:           "已在全部 %[2]d 个客户端启用 %[1]s",
		DisabledMCPAllClients:          "已在全部 %[2]d 个客户端停用 %[1]s",
		NoCompatibleClients:            "%s 没有兼容的客户端",
		EnabledResource:                "已为 %[2]s 启用 %[1]s",
		DisabledResource:               "已为 %[2]s 停用 %[1]s",
		ResourceIncompatible:           "%s 不适用于 %s",
		UpdatesUnavailable:             "当前无法更新来源",
		NoSourceSelected:               "未选择来源",
		VendorOnlyUpdate:               "只有 vendor 来源可以更新",
		UpdatingSource:                 "正在更新 %s…",
		UpdatingAllSources:             "正在更新全部 %d 个 vendor 来源…",
		UpdateFailed:                   "更新失败",
		UpdatePartial:                  "已更新 %d 个来源；部分来源失败",
		UpdateReloadFailed:             "来源已更新，但重新加载目录失败",
		UpdatedSources:                 "已更新 %d 个来源；%d 个发生变化",
		NoSelection:                    "未选择",
		LocalSource:                    "本地",
		VendorBranch:                   "vendor · 分支 %s",
		SourceCheckoutMissing:          "检出缺失 · 请运行 sources update",
		SourceDiscoveryFailed:          "扫描失败 · 技能已暂不加载",
		DiscoveryLabel:                 "发现策略 %s",
		ArchiveReference:               "归档 · 仅供参考",
		TargetsLabel:                   "适用客户端  %s",
		ArchivedLabel:                  "已归档",
		MetadataIssueLabel:             "元数据问题",
		RootShort:                      "管理项目资源和用户级 Agent 文件",
		ResourcesFlag:                  "Agent 资源根目录（默认 ~/.agents/resources）",
		ProjectFlag:                    "项目目录（默认当前目录）",
		LanguageFlag:                   "界面语言：auto、en 或 zh",
		PrettyFlag:                     "即使不在终端中也输出纯文本（不含 ANSI）",
		FieldsFlag:                     "逗号分隔的 JSON 字段投影（作用于 data 或每个列表项）",
		LimitFlag:                      "最多返回的条目数（0 表示不限制）",
		OffsetFlag:                     "返回结果前跳过的条目数",
		ConfirmDeleteFlag:              "重复输入精确的目标 ID 以确认不可逆的 SSOT 删除",
		VersionFlag:                    "输出版本信息",
		SchemaShort:                    "离线输出机器可读的 CLI schema 与错误退出码表",
		ResolveShort:                   "将 Skill、资源 ID、短名称或文件路径解析到其权威源路径与归属",
		SkillGuideCommandShort:         "阅读并安装内嵌在二进制中的 AgentRig 操作 Skill",
		SkillGuideListShort:            "列出 rig 二进制内嵌的指南主题",
		SkillGuideShowShort:            "以 Markdown 输出指定内嵌指南主题（省略主题时输出目录索引）",
		SkillGuideInstallShort:         "将精简的 rig SKILL.md 存根安装到 <dir>/rig/SKILL.md",
		SkillGuideTextFlag:             "输出原始 Markdown 文本",
		SkillGuideDirFlag:              "Skill 安装目录（存在 ~/.agents/resources/skills/local/shared 时默认写入该目录，否则为 ~/.agents/skills）",
		SkillGuideDryRunFlag:           "仅预览将执行的操作，不写入磁盘",
		ListShort:                      "列出目录 Skills 及投影状态",
		EmitJSONFlag:                   "输出 JSON",
		SkillHeader:                    "SKILL",
		NameHeader:                     "名称",
		SourceHeader:                   "来源",
		EnableShort:                    "在一个投影作用域启用 Skill、来源或标签",
		DisableShort:                   "在一个投影作用域停用 Skill、来源或标签",
		ClientFlag:                     "已注册的目标客户端（可重复）",
		SourceFlag:                     "操作来源内所有兼容的 Skills",
		SelectExactlyOne:               "必须且只能选择一个 skill-id、--source 或 --tag",
		AtLeastOneClient:               "至少需要一个 --client",
		UnknownClient:                  "未知客户端 %q",
		UnknownMCPServer:               "未知 MCP server %q",
		UnknownPromptGroup:             "未知系统提示词组 %q",
		SourceNoCompatibleSkills:       "来源 %s 没有适用于 %s 的 Skills",
		EnabledResult:                  "已启用 %d 个 Skill（%s）\n",
		DisabledResult:                 "已停用 %d 个 Skill（%s）\n",
		VersionShort:                   "输出版本信息",
		TUIShort:                       "打开交互式终端界面",
		InitShort:                      "初始化 Agent 资源目录结构",
		InitializedResources:           "已初始化 %s\n",
		ResourcesAlreadyReady:          "%s 已就绪\n",
		ShowShort:                      "查看一个 Skill 及其项目投影",
		StatusShort:                    "按客户端汇总项目投影状态",
		SourceCommandShort:             "管理目录来源仓库",
		SourceListShort:                "列出目录来源",
		SourceAddShort:                 "将 vendor 仓库添加为 Git submodule",
		SourceRemoveShort:              "移除干净的 vendor submodule 及其目录策略",
		SourceRemoved:                  "已移除来源 %s\n",
		MCPCommandShort:                "管理项目级和用户级 MCP servers",
		MCPListShort:                   "列出 MCP servers 及投影状态",
		MCPEnableShort:                 "在一个投影作用域启用 MCP server",
		MCPDisableShort:                "在一个投影作用域停用 MCP server",
		MCPScopeFlag:                   "投影作用域：project 或 global",
		MCPScopeSelected:               "MCP 作用域：%s",
		ResourceScopeFlag:              "投影作用域：project 或 global",
		ResourceScopeSelected:          "%[1]s 作用域：%[2]s",
		MultiScopeResourceListShort:    "列出指定投影作用域内的资源及客户端状态",
		MultiScopeResourceEnableShort:  "在指定投影作用域内为选定客户端启用资源",
		MultiScopeResourceDisableShort: "在指定投影作用域内为选定客户端停用资源",
		PromptCommandShort:             "管理用户级系统提示词文件",
		PromptListShort:                "列出系统提示词组及用户级状态",
		PromptEnableShort:              "为对应用户级客户端启用系统提示词组",
		PromptDisableShort:             "为对应用户级客户端停用系统提示词组",
		PromptBuildShort:               "从源文件构建生成式系统提示词",
		BuiltPrompt:                    "已构建 %[1]s：%[2]s（%[3]d bytes，发生变化：%[4]t）",
		BuildingPrompt:                 "正在构建 %s…",
		PromptBuildFailed:              "提示词构建失败",
		PromptBuildUnavailable:         "%s 使用 tree 投影，不需要构建",
		CommandsCommandShort:           "管理项目级和用户级命令文件",
		HooksCommandShort:              "管理项目级 Hook 文件、Hook bundle、策略和审计",
		AgentsCommandShort:             "管理用户级和项目级 Agent 文件",
		OutputStylesCommandShort:       "管理用户级输出样式文件",
		ProjectResourceListShort:       "列出项目级资源及客户端状态",
		ProjectResourceEnableShort:     "为选定客户端启用项目级资源",
		ProjectResourceDisableShort:    "为选定客户端停用项目级资源",
		UserResourceListShort:          "列出用户级资源及客户端状态",
		UserResourceEnableShort:        "为选定客户端启用用户级资源",
		UserResourceDisableShort:       "为选定客户端停用用户级资源",
		PromptHeader:                   "提示词",
		FilesHeader:                    "文件",
		PromptFileSummary:              "%d 个 Markdown 文件 · %s",
		UpdateShort:                    "从跟踪分支更新 vendor 来源",
		DoctorShort:                    "检查项目资源和用户级 Agent 文件",
		IncludeArchiveFlag:             "包含归档来源",
		NameFlag:                       "来源名称",
		BranchFlag:                     "跟踪分支",
		SourceScopeFlag:                "将整个来源限制为一个已注册客户端",
		SkillPathFlag:                  "权威 Skill 目录路径（可重复）",
		SparseFlag:                     "附加稀疏检出路径（可重复）",
		DiscoveryPriorityFlag:          "来源发现策略优先级（可重复）",
		DryRunFlag:                     "只检查更新，不修改 submodule",
		SourceAdded:                    "已添加来源 %s\n",
		SourceNameRequired:             "需要来源名称（无法从 URL 推导）；请传 --name",
		BranchHeader:                   "分支",
		CurrentHeader:                  "当前版本",
		RemoteHeader:                   "远端版本",
		ChangedHeader:                  "有更新",
		PathHeader:                     "路径",
		SkillsHeader:                   "SKILLS",
		KindHeader:                     "类型",
		DiscoveryHeader:                "发现策略",
		ClientHeader:                   "客户端",
		StateHeader:                    "状态",
		TargetHeader:                   "目标",
		ReasonHeader:                   "原因",
		MigrateShort:                   "把以裸仓库名注册的 vendor 检出迁移到 owner 目录下",
		MigrateDryRunFlag:              "只报告将要执行的迁移，不做任何改动",
		MigrateNothingToDo:             "所有 vendor 来源都已带 owner 前缀\n",
		MigrateSkipped:                 "已跳过",
		MigrateMoved:                   "已迁移",
		MigrateFailed:                  "失败，未改动",
		MigrateRolledBack:              "已回滚",
		MigrateRollbackFailed:          "停在迁移中途，回滚失败",
		MigrateRelinkNotice:            "其它项目里的投影仍指向旧路径，需要在那些项目里重新启用对应 Skill\n",
		EnabledHeader:                  "已启用",
		DisabledHeader:                 "已停用",
		IssuesHeader:                   "问题",
		IncompatibleHeader:             "不兼容",
		DoctorHealthy:                  "健康",
		DoctorFoundIssues:              "doctor 发现 %d 个投影问题",
		UnknownSkill:                   "未知 Skill %q",
		UnknownSource:                  "未知来源 %q",
		ArchivedCannotCLIEnable:        "归档来源 %s 仅供参考，不能启用",
		SourceNotVendor:                "来源 %s 不是可更新的 vendor 来源",
		NoVendorSources:                "未选择 vendor 来源",
		UpdatePrunedSummary:            "更新后清理了 %d 条已从来源移除的失效投影：",
		UpdateRefreshedSummary:         "更新后刷新了 %d 条受管副本投影：",
		UpdatePruneFailed:              "部分失效投影未能清理：%v",
		PruneNoOrphans:                 "未发现失效投影",
		PruneDryRunSummary:             "发现 %d 条失效投影，加 --yes 执行清理：",
		ChangedYes:                     "是",
		ChangedNo:                      "否",
		UsageHeading:                   "用法",
		AliasesHeading:                 "别名",
		ExamplesHeading:                "示例",
		AvailableCommandsHeading:       "可用命令",
		AdditionalCommandsHeading:      "其他命令",
		FlagsHeading:                   "选项",
		GlobalFlagsHeading:             "全局选项",
		AdditionalHelpHeading:          "其他帮助主题",
		MoreInformationHint:            "使用 \"%s [command] --help\" 查看命令详情。",
		HelpFlag:                       "显示当前命令帮助",
		HelpCommandShort:               "查看任意命令的帮助",
		HelpDelete:                     "删除",
		DeleteConfirmTitle:             "确认删除",
		DeleteConfirmSource:            "将从磁盘删除来源 %s 及其全部 %d 个技能,不可撤销。",
		DeleteConfirmSkill:             "将从磁盘删除技能 %s,不可撤销。",
		DeleteConfirmHint:              "[y] 删除   [n/esc] 取消",
		Deleting:                       "正在删除 %s…",
		DeletedSource:                  "已删除来源 %s",
		DeletedSkill:                   "已删除技能 %s",
		DeleteFailed:                   "删除失败",
		DeleteReadOnlySkill:            "只读来源:请删除整个来源或 disable 技能,不能单独删除其中的技能",
		DeleteArchivedUnsupported:      "归档引用不能在此删除",
		DeleteUnavailable:              "仅技能来源支持删除",
		DeleteConfirmMCP:               "将从目录删除 MCP 服务器 %s,不可撤销。",
		DeletedMCPServer:               "已删除 MCP 服务器 %s",
		HelpAdd:                        "新建",
		HelpDiscover:                   "发现未纳管项",
		HelpErrors:                     "错误详情",
		DiscoverTitle:                  "未纳管 Skills",
		DiscoverClientHeader:           "客户端",
		DiscoverScopeHeader:            "作用域",
		DiscoverNameHeader:             "名称",
		DiscoverPathHeader:             "路径",
		NothingUnmanaged:               "没有发现未纳管的 Skills。",
		DiscoverHint:                   "[enter/space] 纳管   [esc/o] 关闭",
		DiscoverFailed:                 "无法发现未纳管的 Skills",
		DiscoverFound:                  "发现 %d 个未纳管 Skill",
		AdoptConfirmTitle:              "确认纳管",
		AdoptConfirmPrompt:             "将 %s 纳管为 %s？",
		AdoptConfirmHint:               "[y] 纳管   [n/esc] 取消",
		AdoptedStatus:                  "已纳管 %s",
		AdoptRefusedStatus:             "拒绝纳管 %s：%s",
		AdoptFailedStatus:              "纳管 %s 失败：%s",
		AdoptStrandedStatus:            "%s 停在纳管中途：%s",
		ErrorPanelTitle:                "错误详情",
		ErrorPanelHint:                 "[e/esc] 关闭",
		AddMCPUnavailable:              "仅 MCP 标签页支持添加服务器",
		AddUnavailable:                 "新建仅在 Skills 和 MCP 标签页可用",
		AddMenuTitle:                   "添加到 Skills 目录",
		AddMenuRepo:                    "添加远程 repo 来源",
		AddMenuLocal:                   "创建本地 Skill",
		AddRepoTitle:                   "仓库 URL(GitHub 或 GitLab)",
		AddRepoRequired:                "需要仓库 URL",
		AddRepoUnavailable:             "此处无法添加远程来源",
		AddingRepo:                     "正在添加来源 %s…",
		AddFailed:                      "添加失败",
		SourceAddedStatus:              "已添加来源 %s",
		CreateSkillNameTitle:           "Skill 名称",
		CreateSkillNameInvalid:         "只能用字母、数字、点、连字符或下划线",
		CreateSkillDescTitle:           "描述(可选)",
		MCPFormTitle:                   "粘贴 MCP JSON",
		MCPNamePromptTitle:             "为粘贴的对象指定服务器名称",
		MCPNameRequired:                "需要服务器名称",
		MCPServerExists:                "MCP 服务器已存在:%s",
		MCPServersAdded:                "已添加 %d 个 MCP 服务器",
		MCPServerAdded:                 "已添加 MCP 服务器 %s",
		MCPTransportAmbiguous:          "无法推断 transport;stdio 用 --command,http 用 --url",
		DeleteNeedsConfirmation:        "%s 将从磁盘永久删除;请加 --confirm %[1]s 确认",
		DeleteUnknownTarget:            "未知的技能或来源:%s",
		DeleteVendorViaSourceRemove:    "%s 是 vendor 来源,请改用 `sources remove`",
		SkillsCommandShort:             "列出、纳管、查看、启用、停用、创建或删除目录技能",
		SkillsCreateShort:              "生成一个新的本地 Skill 骨架",
		SkillCreated:                   "已在 %s 创建本地 Skill",
		SkillsDeleteShort:              "从资源 SSOT 删除本地技能或组目录",
		SkillsPruneShort:               "清理已从来源移除的 Skill 投影",
		SkillsDiscoverShort:            "发现客户端目标目录中未受管理的 Skills",
		SkillsDiscoverScopeFlag:        "发现作用域：project、global 或 all",
		SkillsAdoptShort:               "将未受管理的 Skills 纳入本地目录",
		SkillsAdoptScopeFlag:           "本地作用域：shared 或已注册客户端 ID",
		SkillsAdoptGroupFlag:           "组目录（默认使用与 Skill 同名的独立组）",
		AdoptAdopted:                   "已纳管",
		AdoptRefused:                   "已拒绝",
		AdoptFailed:                    "失败",
		AdoptStranded:                  "停在纳管中途",
		MCPAddShort:                    "在目录中注册新的 MCP 服务器",
		MCPImportShort:                 "从粘贴的 JSON 定义添加 MCP 服务器",
		MCPImportFileFlag:              "从文件读取 JSON 定义",
		MCPImportNameFlag:              "为裸(无键)对象指定服务器名称",
		MCPImportNameRequired:          "裸 MCP 对象需要 --name",
		MCPRemoveShort:                 "从目录移除 MCP 服务器",
		HooksAuditShort:                "只读审计各客户端可运行的全部 Hook",
		HooksAuditClientFlag:           "要审计的客户端（可重复；默认所有具备用户 Hook 适配器的客户端）",
		HooksRunShort:                  "按 policy.yaml 运行 Hook bundle 的处理程序（原生 Hook 配置调用的命令）",
		HooksRunClientFlag:             "调用此命令的原生 Hook 所属客户端",
		ClientLacksUserHooks:           "客户端 %s 没有用户 Hook 适配器",
		ProjectNotDirectory:            "项目 %s 不是目录",
		HookEventHeader:                "事件",
		HookTypeHeader:                 "类型",
		HookOwnerHeader:                "归属",
		HookTrustHeader:                "信任",
		HookErrorHeader:                "错误",
		HookCodeHeader:                 "代码",
		HookMessageHeader:              "信息",
		HooksAuditNoHooks:              "无 Hook",
		HooksAuditSourceErrors:         "来源错误",
		HooksAuditDiagnostics:          "诊断",
		HooksAuditSummary:              "共 %d 个 Hook：%d 个启用、%d 个停用、%d 个受信任门控、%d 个未知",
		HooksAuditIncomplete:           "不完整：%d 个来源无法读取，上表缺少它们声明的 Hook",
		HooksBundleShort:               "管理用户级 Hook bundle",
		HooksBundleListShort:           "列出 Hook bundle 及其客户端投影状态",
		HooksBundleEnableShort:         "将用户级 Hook bundle 安装到选定或全部兼容客户端",
		HooksBundleDisableShort:        "从选定或全部兼容客户端移除用户级 Hook bundle",
		HooksBundleClientFlag:          "具备用户 Hook 适配器的目标客户端（可重复；默认全部兼容客户端）",
		HooksBundleRootLabel:           "Bundle 目录：%s",
		HooksBundleEmpty:               "无 Hook bundle",
		HooksBundleHeader:              "BUNDLE",
		DescriptionHeader:              "描述",
		HooksBundleAlreadyEnabled:      "%[1]s 已在 %[2]s 启用（无变更）",
		HooksBundleAlreadyDisabled:     "%[1]s 已在 %[2]s 停用（无变更）",
		HooksBundleDisableShifts:       "移除该 bundle 将移动 %d 个 Codex Hook 分组索引，移动后的 Codex 信任审批需要重新确认：",
		HooksBundleWarning:             "警告：%s",
		HooksPolicyShort:               "查看或编辑运行时 Hook 策略（policy.yaml），不改写客户端配置",
		HooksPolicyShowShort:           "查看 Hook 策略规则与生效配置",
		HooksPolicySetShort:            "在 policy.yaml 中设置运行时 Hook 策略字段",
		HooksPolicyUnsetShort:          "在 policy.yaml 中清除运行时 Hook 策略字段",
		HooksPolicyScopeFlag:           "策略覆盖作用域：<bundle> 或 <bundle>/<handler>（默认顶层）",
		HooksPolicyEnabledFlag:         "启用或禁用处理程序：true 或 false",
		HooksPolicyIncludeFlag:         "包含的绝对仓库路径或 glob（可重复）",
		HooksPolicyExcludeFlag:         "排除的绝对仓库路径或 glob（可重复）",
		HooksPolicyClearReposFlag:      "清空仓库作用域（不限仓库；带 --scope 时覆盖继承的仓库限制）",
		HooksPolicyTimeoutFlag:         "策略超时时间，如 20s 或整数秒",
		HooksPolicyFailModeFlag:        "基础设施失败时的行为：open 或 closed",
		HooksPolicyUnsetEnabledFlag:    "清除 enabled",
		HooksPolicyUnsetReposFlag:      "清除 repos",
		HooksPolicyUnsetTimeoutFlag:    "清除 timeout",
		HooksPolicyUnsetFailModeFlag:   "清除 failMode",
		HooksPolicyUnsetAllFlag:        "清除所选作用域内的全部字段",
		HooksPolicyPathLabel:           "策略文件：%s",
		HooksPolicyScopeLabel:          "作用域：%s",
		HooksPolicyTopLevelLabel:       "顶层规则",
		HooksPolicyOverridesLabel:      "覆盖规则",
		HooksPolicyEffectiveLabel:      "生效配置",
		HooksPolicyNoneSet:             "（无）",
		HooksPolicyUpdated:             "已更新 Hook 策略：%s",
		HooksPolicyUnchanged:           "Hook 策略无变更：%s",
		HooksPolicyHandlerHeader:       "处理程序",
		HooksPolicyAdapterHeader:       "适配器",
		HooksPolicyReposHeader:         "仓库范围",
		HooksPolicyTimeoutHeader:       "超时",
		HooksPolicyFailModeHeader:      "失败策略",
		HooksPolicyFallbackNotice:      "警告：%s 在 %s %s 上不满足原生约束：%s；运行时将应用 fallback %s",
		HookScopeSelected:              "Hook 作用域：%s",
		HookBundlesLoadFailed:          "无法加载 Hook bundle",
		HookBundleHandlersLabel:        "处理程序  %s",
		EnabledHookBundleAllClients:    "已在全部 %[2]d 个兼容客户端启用 %[1]s",
		DisabledHookBundleAllClients:   "已在全部 %[2]d 个兼容客户端停用 %[1]s",
		HooksBundleShiftsNotice:        "%d 个 Codex 索引移动需重新确认信任",
		HooksBundleWarningsNotice:      "%d 条清理警告",
		HooksBundleShiftDetail:         "Codex 索引移动（需重新确认信任）：%s",
		NoticePanelTitle:               "提示详情",
		PluginCommandShort:             "跨 Skills、MCP、Hooks 与文件资源管理复合插件",
		PluginListShort:                "列出复合插件及客户端状态",
		PluginShowShort:                "查看一个复合插件的资源明细与各客户端状态",
		PluginValidateShort:            "校验单个或全部复合插件清单及 SSOT 引用",
		PluginEnableShort:              "为选定或全部兼容客户端原子启用一个复合插件",
		PluginDisableShort:             "为选定或全部兼容客户端原子停用一个复合插件",
		PluginClientFlag:               "目标客户端（可重复；默认全部兼容客户端）",
		PluginDryRunFlag:               "仅执行预检并输出计划变更，不改动磁盘",
		PluginHeader:                   "插件",
		PluginItemsHeader:              "条目",
		PluginRootLabel:                "插件目录：%s",
		PluginEmpty:                    "无插件",
		PluginLoadFailed:               "无法加载插件",
		EnabledPluginAllClients:        "已在全部 %[2]d 个兼容客户端启用 %[1]s",
		DisabledPluginAllClients:       "已在全部 %[2]d 个兼容客户端停用 %[1]s",
		PluginAlreadyEnabled:           "%[1]s 已在 %[2]s 启用（无变更）",
		PluginAlreadyDisabled:          "%[1]s 已在 %[2]s 停用（无变更）",
		PluginDryRunEnable:             "将要为 %[2]s 启用 %[1]s",
		PluginDryRunDisable:            "将要为 %[2]s 停用 %[1]s",
		PluginValid:                    "有效",
		PluginSharedWithHeader:         "共享插件",
		PluginWarning:                  "警告：%s",
		PluginDisableShifts:            "停用该插件将移动 %d 个 Codex Hook 分组索引，移动后的 Codex 信任审批需要重新确认：",
		SkillsTagCommandShort:          "按领域标签分组管理 Skills",
		SkillsTagListShort:             "列出已配置的 Skill 标签与成员数量",
		SkillsTagShowShort:             "查看单个标签分组及其解析出的 Skills",
		SkillsTagAddShort:              "创建标签或向标签添加来源、Skill、排除项与描述",
		SkillsTagRemoveShort:           "从标签移除来源、Skill、排除项或删除整个标签",
		TagHeader:                      "标签",
		TagsHeader:                     "标签",
		SkillsCountHeader:              "SKILLS",
		SourcesCountHeader:             "来源数",
		TagFilterFlag:                  "按标签筛选（可重复；需同时满足全部标签）",
		TagToggleFlag:                  "操作标签分组内所有兼容的 Skills",
		TagSourceFlag:                  "要添加的来源 ID（可重复）",
		TagSkillFlag:                   "要添加的 Skill ID（可重复）",
		TagExcludeFlag:                 "从来源继承中排除的 Skill ID（可重复）",
		TagRemoveSourceFlag:            "要移除的来源 ID（可重复）",
		TagRemoveSkillFlag:             "要移除的 Skill ID（可重复）",
		TagRemoveExcludeFlag:           "要取消排除的 Skill ID（可重复）",
		TagDescriptionFlag:             "供人和 Agent 路由参考的标签说明",
		TagRemoveAllFlag:               "删除整个标签",
		TagSourcesLabel:                "来源：%s",
		TagExcludeLabel:                "排除：%s",
		UnknownTag:                     "未知标签 %q",
		TagEmpty:                       "尚未配置任何标签",
		TagNoResolvedSkills:            "标签 %q 下没有解析出的 Skills",
		TagNoCompatibleSkills:          "标签 %s 没有适用于 %s 的 Skills",
		TagUpdated:                     "已更新标签 #%s（%d 个 Skill）",
		TagRemoved:                     "已删除标签 #%s",
		TagSkippedGlobalNote:           "已跳过 %d 个全局生效的 Skill",
		TagsLabel:                      "标签  %s",
		HelpGroupMode:                  "按来源/标签分组",
		HelpEditTags:                   "编辑标签",
		GroupBySourceLabel:             "来源",
		GroupByTagLabel:                "标签",
		GroupModeSelected:              "当前分组：按%s",
		UntaggedGroupLabel:             "未分类",
		TagSkillHeader:                 "标签 / SKILL",
		TagEditUnavailable:             "仅可在 Skill 或来源行编辑标签",
		TagEditArchivedUnsupported:     "归档的 Skill 与来源不能打标签",
		TagEditSelectTitle:             "编辑 %s 的标签",
		TagEditNewTitle:                "新增标签（英文逗号分隔，可选）",
		TagEditNewPlaceholder:          "例如：ui, writing, video-edit",
		TagsSaved:                      "已更新 %s 的标签",
		EnabledTagAllClients:           "已为 #%[1]s 启用全部 %[2]d 个兼容投影",
		DisabledTagAllClients:          "已在全部客户端停用 #%[1]s（%[2]d 个兼容投影）",
		TagGroupMeta:                   "%d 个 Skill · %d 个来源",
	},
}

func New(language Language) Translator {
	if language != Chinese {
		language = English
	}
	return Translator{language: language}
}

func Resolve(configured string, environment map[string]string) (Translator, error) {
	value := strings.ToLower(strings.TrimSpace(configured))
	if value == "" || value == "auto" {
		value = detectedLocale(environment)
	}
	var language Language
	switch {
	case strings.HasPrefix(value, "zh"):
		language = Chinese
	case value == "", value == "c", strings.HasPrefix(value, "c."), value == "posix", strings.HasPrefix(value, "en"):
		language = English
	default:
		return Translator{}, fmt.Errorf("unsupported language %q; use auto, en, or zh", configured)
	}
	return Translator{language: language}, nil
}

func FromEnvironment(configured string) (Translator, error) {
	environment := map[string]string{
		"LC_ALL":      os.Getenv("LC_ALL"),
		"LC_MESSAGES": os.Getenv("LC_MESSAGES"),
		"LANG":        os.Getenv("LANG"),
	}
	return Resolve(configured, environment)
}

func (t Translator) Language() Language {
	return t.language
}

func (t Translator) Text(key Key, arguments ...any) string {
	message, ok := messages[t.language][key]
	if !ok {
		message = messages[English][key]
	}
	if message == "" {
		message = string(key)
	}
	if len(arguments) == 0 {
		return message
	}
	return fmt.Sprintf(message, arguments...)
}

func detectedLocale(environment map[string]string) string {
	for _, key := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if value := strings.TrimSpace(environment[key]); value != "" {
			return strings.ToLower(value)
		}
	}
	return "en"
}
