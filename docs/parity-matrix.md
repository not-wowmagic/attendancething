# Python characterization -> Go parity matrix

The Python suite (`tests/`, 153 tests on the PR-16 tree, preserved at tag
`v0.1.0-python-final`, commit `416d69c`) is the behaviour contract the Go rewrite
inherited. This file records, matrix by matrix, the Go test that owns each
contract now, so deleting `app/`, `tests/` and the Python scripts removes no
coverage. Every entry was checked against the Go test body (not only its name)
during PR-16; the command to re-run the whole matrix is in the last section.

Two kinds of rows exist:

- **direct** - the Go test asserts the same observable behaviour (status, copy,
  stored rows, audit metadata, headers, body content);
- **divergence** - the Go test asserts the deliberate, ledger-numbered difference
  (`D<n>` rows in `docs/rewrite-ledger.md`).

## Health, probes, static surface

| Python test | Go test (`internal/http`) |
| --- | --- |
| `test_characterization_health.py::test_health_ok_offline_shape` | `TestHealth` (`server_test.go`); readiness fields `db`/`schema_version` added in D44 |
| `::test_health_has_no_auth` | `TestHealth` (anonymous `GET /health`, no cookie) |
| `::test_captive_probes_redirect_to_root[...]` (5 paths) | `TestProbesRedirectToRoot` (`server_test.go`), 5-path table |
| `test_golden_html.py` script/href presence (static assets) | `TestStaticFromEmbed`, `TestStaticDirAndMissing404` |
| - (Go-only) | `TestHealthUnavailableWithoutStore`, `TestHealthMigrationsPending`, `TestHealthSchemaNewerThanBinary`, `TestSecurityHeadersExactOnRoutes`, `TestUnknownPath404Page`, `TestErrorPage500` |

## Public form GET states

| Python test | Go test |
| --- | --- |
| `test_characterization_public_form.py::test_open_event_shows_unlocked_form_with_hardcoded_sections` | `TestPublicFormOpenStateAndSession` (`attendance_test.go`); sections come from the DB per item 45 |
| `::test_no_event_today_message_and_no_form` | `TestPublicFormNoneUpcomingClosedStates` |
| `::test_upcoming_event_is_locked_with_not_open_message` | `TestPublicFormNoneUpcomingClosedStates` (D17 resolver) |
| `::test_closed_window_event_is_locked_with_closed_message` | `TestPublicFormNoneUpcomingClosedStates` + `TestResolveCurrentEventTable` (D17) |
| `::test_used_session_revisit_shows_prior_result` | `TestPublicFormUsedOverrideAndLockedStates` |
| `::test_used_session_without_attendance_shows_device_locked` | `TestPublicFormUsedSessionWithoutStudent` |
| `::test_override_allowed_session_sees_staff_message` | `TestPublicFormUsedOverrideAndLockedStates` |
| - (Go-only) | `TestPublicSessionExpiryBoundary` (24 h server-side), `TestPublicFormPinSelection`, `TestPublicFormFreeTextSectionFallback`, `TestPublicFormDateOnlyRendersInAnyZone` |

## `POST /attendance` decision matrix

| Python test | Go test (`attendance_post_test.go` unless noted) |
| --- | --- |
| `test_characterization_attendance.py::test_success_present` | `TestAttendanceHappyPresentAndUsedSession` |
| `::test_success_late_after_late_after` | `TestAttendanceHappyLate` |
| `::test_duplicate_from_fresh_session` | `TestAttendanceHappyPresentAndUsedSession` (second device → duplicate copy) |
| `test_attendance.py::test_database_is_final_duplicate_authority` | `TestAttendanceDuplicateRaceUniqueViolation`, `TestDuplicateStormParallelSubmitsRecordExactlyOneRow` (race lane) |
| `::test_device_used_second_student_same_session` | `TestAttendanceNotEligibleDuplicateDeviceUsed` |
| `::test_not_eligible_student` | `TestAttendanceNotEligibleDuplicateDeviceUsed` |
| `::test_ambiguous_student_records_failure` | `TestAttendanceIdentityPaths` (ambiguous arm + failure audit) |
| `::test_student_not_found_records_failure` | `TestAttendanceIdentityPaths` (not-found arm + failure audit) |
| `::test_rate_limited_after_five_failures` | `TestAttendanceRateLimitedAfterFiveFailures`; boundary/window slide in `TestAttendanceRateLimitBoundaryAndWindowSlide`, shared IP in `TestAttendanceRateLimitSharedByIP` |
| `::test_closed_window_rejected` | `TestAttendanceWindowRejections` |
| `::test_not_open_yet_rejected` | `TestAttendanceWindowRejections` |
| `::test_bad_csrf_rejected` | `TestAttendanceBadCSRFAndNoEvent`; whole retry matrix in `TestSecurityRegressionMatrix` |
| `::test_no_event_today_conflict` | `TestAttendanceBadCSRFAndNoEvent` (409, no cookies) |
| `test_attendance.py::test_audited_override_allows_exactly_one_more_submission` | `TestAttendanceOverrideAllowsExactlyOneMoreAttempt` (race lane), `TestSessionOverrideEndToEndPublicSecondSubmission` |
| `test_attendance.py::test_missing_student_rate_limit` | `TestAttendanceRateLimitedAfterFiveFailures` |
| `test_attendance.py::test_unknown_student_and_window`, `::test_late_attendance` | `TestAttendanceIdentityPaths`, `TestAttendanceHappyLate` |
| `::test_pin_and_event_code_fields_are_ignored_divergence` | **Divergence (D18):** `TestAttendancePINAndCodeNewEnforcement`, `TestAttendanceWrongPINAndWrongCodeShareOneResponse` |
| - (Go-only) | `TestAttendanceUnicodeIdentity` (D20), `TestAttendancePINNeverWrittenToAuditOrFailureRows`, `TestAttendancePINTimingNote`, `TestAttendanceOverrideDoesNotBypassChecks`, `TestCheckout*` (PR-09 surface) |

## Stored secrets (migrated Python database)

| Python test | Go test |
| --- | --- |
| `test_security.py::test_argon2_password_hashing` | `internal/auth` `TestPythonFixtureVectorsVerify`, `TestHashPasswordRoundTrip`, `TestParsePHCReadsStoredParams`, `TestMalformedPHCFailsClosed` |
| `test_security.py::test_roles_are_hierarchical` | `internal/auth` `TestRoleLevelOrdering`, `TestHasRole` |
| - (Python DB proof, executed once per PR) | `TestPythonStoredPINAndCodeVerifyAfterMigration`, `TestDisabledPythonCodeNoLongerVerifies` (`attendance_storage_test.go`; fixture is now generated in Go from the captured Python DDL, see the ledger) |

## Admin authentication and authorisation

| Python test | Go test (`login_test.go` unless noted) |
| --- | --- |
| `test_characterization_admin_auth.py::test_login_page_renders` | `TestLoginPageRenders` |
| `::test_login_success_redirects_and_audits` | `TestLoginSuccess` |
| `::test_login_wrong_password_401_and_audit` | `TestLoginFailuresGeneric401` |
| `::test_login_unknown_username_same_generic_401` | `TestLoginFailuresGeneric401` (D16 dummy verify) |
| `::test_login_inactive_user_rejected` | `TestLoginFailuresGeneric401` |
| `::test_login_has_no_rate_limit_in_python` | **Divergence (D15):** `TestLoginRateLimitAndWindowExpiry`, `TestLoginConcurrentBurstIsRateLimitedAtomically`, `TestSuccessfulLoginResetsLimiter` |
| `::test_logout_invalidates_session_and_audits` | `TestLogoutFlowCSRFAndInvalidation` |
| `::test_logout_bad_csrf_403_and_session_survives` | `TestLogoutFlowCSRFAndInvalidation` |
| `::test_expired_session_redirects_to_login` | `TestExpiredInactiveAndUnknownSessionsRedirect` (expired, inactive, unknown, at-expiry boundary) |
| `::test_deactivated_user_session_stops_working` | `TestExpiredInactiveAndUnknownSessionsRedirect` + `TestToggleDeactivateKillsSessionsAndActivateRestores` |
| `::test_dashboard_json_shape_and_counts` | `TestDashboardJSONPythonShapeAndValues`, `TestDashboardJSONZeroState` |
| `::test_role_matrix_get_routes[...]` (4 roles × 9 routes) and `::test_unauthenticated_redirects_to_login[...]` | `TestRoleMatrix` (`auth_test.go`, dummy handler over `routeMinimums` × 4 roles + anonymous) and the real-router matrices `TestPR08RouteMatrixRealRouter`, `TestPR10RouteMatrixRealRouter`, `TestEventsRouteMatrixRealRouter`, `TestStudentsRouteMatrixRealRouter`; `TestRouteMinimumsCoverEveryAdminRoute` parses `server.go` and fails if a `/admin` route is missing from the matrix |
| - (Go-only) | `TestCSRFRotationOnLogin`, `TestLoginSecureCookieFlag`, `TestLoginCredentialsInQueryRejected`, `TestLogoutCSRFInQueryRejected`, `TestLoginTimingBudget` |

## Events

| Python test | Go test (`events_test.go` unless noted) |
| --- | --- |
| `test_characterization_events.py::test_create_event_success_hashes_code_and_audits` | `TestCreateEventStoresCodeAndAudit` |
| `::test_create_with_assign_all_assigns_only_active_students` | `TestCreateEventAssignAllAssignsOnlyActiveStudents` |
| `::test_create_equal_boundary_times_allowed` | `TestCreateEventTimeOrderMatrix` (equality rows) |
| `::test_create_time_order_violation_400` | `TestCreateEventTimeOrderMatrix` |
| `::test_create_bad_event_codes_400` | `TestCreateEventCodeValidation` |
| `::test_create_requires_event_admin_and_csrf` | `TestEventRoutesDenyBelowEventAdminAndBadCSRF`, `TestEventActionRoutesRoleAndCSRFGate` |
| `::test_assign_all_adds_missing_and_is_idempotent` | `TestAssignAllExistingIsIdempotentAndAudited` |
| `::test_rotate_code_disables_old_and_adds_new` | `TestRotateCodeInvalidatesOldCodeEndToEnd` |
| `::test_rotate_code_validation_and_closed_event_404` | `TestRotateCodeValidationAndClosedEvent` |
| `::test_close_event_disables_codes_and_audits` | `TestCloseEventDisablesCodesAndIsRepeatable` |
| `::test_close_missing_event_404` | `TestCloseEventDisablesCodesAndIsRepeatable` |
| - (Go-only) | `TestEventDetailShowsScheduleCountsAndActions`, `TestEventEdit*` (D21), `TestCreateEventFailureRollsBackEveryWrite`, `TestEventsTemplateFailureIsTemplated500` |

## Students, import, PIN, manual attendance

| Python test | Go test (`internal/http`) |
| --- | --- |
| `test_characterization_students.py::test_search_by_name_number_program_section` | `TestStudentsPageSearchMatchesPythonFields` |
| `::test_search_no_match_message` | `TestStudentsPageSearchMatchesPythonFields` |
| `::test_students_page_denied_to_viewer` | `TestStudentsRouteMatrixRealRouter`, `TestRoleMatrix` |
| `::test_import_creates_and_skips_existing` | `TestImportCreatesSkipsExistingAndAudits` |
| `::test_import_missing_columns_400`, `::test_import_empty_file_400` | `TestImportHeaderAndBodyErrors` |
| `::test_import_bad_pin_400_and_nothing_persisted` | **Divergence (D24/D25):** `TestImportConflictMatrix`, `TestImportRejectsRowsButCommitsAcceptedOnes` |
| `::test_import_requires_event_admin_and_csrf` | `TestStudentsRouteMatrixRealRouter`, `TestImportHeaderAndBodyErrors` |
| `::test_regenerate_pin_shows_once_and_rehashes` | `TestRegeneratePINOneTimeDisplayNoStoreAndNoLeaks`, `TestRegeneratePINOldPINStopsPublicCheckIn` |
| `::test_regenerate_pin_unknown_student_404` | `TestRegeneratePINRoleCSRFAndMissingStudent` |
| `::test_regenerate_pin_requires_event_admin` | `TestRegeneratePINRoleCSRFAndMissingStudent`, `TestStudentsRouteMatrixRealRouter` |
| `::test_manual_attendance_creates_and_audits` | `TestManualAttendanceCreatesAndAuditsPreviousStatus` |
| `::test_manual_attendance_updates_existing_status` | `TestManualAttendanceUpdatesExistingWithPreviousStatus` |
| `::test_manual_attendance_validation` | `TestManualAttendanceReasonBoundaryAndStatuses` |
| `::test_manual_attendance_denied_to_viewer` | `TestManualAttendanceRolesCSRFAndIDs` |
| - (Go-only) | `TestStudentsPagePaginationAndLinks` (D26), `TestStudentsPageSectionFilterUsesDistinctSections`, `TestStudentEdit*` (D27), `TestStudentDeactivateBlocksPublicCheckIn`, `TestImportResultPageIsRefreshSafe`, `TestImportErrorReportDownload`, `TestImportOversizedChunkedBodyIsCapped` |

## Reports (CSV + PDF) and their audit rows

| Python test | Go test |
| --- | --- |
| `test_characterization_reports.py::test_csv_report_content_and_audit` | `TestCSVReportContentAuditAndHeaders` (`reports_test.go`): header/order, CRLF, values, attachment filename, `report_exported` row |
| `::test_csv_report_unknown_event_is_header_only_200` | `TestCSVReportUnknownEventHeaderOnly200` (D10, D31) |
| `::test_pdf_report_magic_and_audit` | `TestPDFReportHandlerMagicAuditAnd404` (`report_pdf_test.go`): `%PDF`, content type, filename, inflated text, audit |
| `::test_pdf_report_unknown_event_404` | `TestPDFReportHandlerMagicAuditAnd404` |
| - (Go-only) | `TestCSVReportQuotingRoundTrip`, `TestCSVReportAnonymousRedirects`, `TestReportsTimeOutColumnParity`, `TestReportsTimeOutParityCSVVsPDF`, `TestBuildReportPDFAccentsPagesAndPerf1000`, `TestPDFReportHandler1000RowsEndToEndPerf` |

## Sessions, override, users, audit, backup

| Python test | Go test (`internal/http`) |
| --- | --- |
| `test_characterization_reports.py::test_sessions_page_lists_used_and_empty_state` | `TestSessionsPageListsUsedAndEmptyState` |
| `::test_override_validation_errors` | `TestSessionOverrideValidationAuditAndGuards` |
| `::test_override_unused_session_404_and_audit` | `TestSessionOverrideValidationAuditAndGuards` |
| `::test_override_denied_to_staff` | `TestSessionOverrideValidationAuditAndGuards`, `TestPR08RouteMatrixRealRouter` |
| `::test_create_user_success_and_audit` | `TestCreateUserSuccessAuditAndList` |
| `::test_create_user_validation` | `TestCreateUserValidationOrderAndCopies` |
| `::test_create_user_denied_to_event_admin` | `TestUsersDeniedBelowSuperAdmin` |
| `::test_audit_page_lists_actions` | `TestAuditPageFiltersEscapingAndPaging` |
| `::test_audit_trail_records_each_action` | The action tests above assert their own audit rows (`auditRows(t, store, "<action>")`); `TestAuditPageTimezoneRollover` pins the display zone |
| `::test_backup_route_creates_record_and_file` | `TestBackupCreatesCopyRecordAndAudit` |
| `::test_backup_ignores_database_url_and_500s_without_hardcoded_file` | **Divergence (D9/D34):** `TestBackupCreatesCopyRecordAndAudit` proves the configured path works (Python 500s); `TestBackupRoleDenialAndFailure500`, `TestBackupTargetForBlockedRootReturns` |
| - (Go-only) | `TestToggle*` (D33/D35), `TestAccountPasswordChangeFlowAndSessionInvalidation`, `TestAdminPasswordResetFlow`, `TestBackupsListDownloadVerifyOK`, `TestPrunePreview*` (D37) |

## Harness and infrastructure tests

| Python test | Go equivalent |
| --- | --- |
| `test_seed_copy.py::test_build_creates_all_11_production_tables` | `internal/migrate` `TestFreshDBAppliesV1AndV2`, `TestSchemaEquivalence` (fixture built from the captured Python DDL) |
| `test_seed_copy.py::test_each_window_kind_builds[...]`, `::test_open_window_times_are_in_order` | `TestResolveCurrentEventTable`, `TestAttendanceWindowRejections`, `TestPublicFormNoneUpcomingClosedStates` cover the four window kinds against the repo, not the fixture builder |
| `test_seed_copy.py::test_copy_is_mutation_isolated_from_fixture` | `TestPythonFixtureInPlaceCompat` (checksum comparison on a copy) |
| `test_client_binding.py::test_interleaved_clients_keep_their_own_databases` | N/A by construction: Go tests build one server + one `t.TempDir()` DB per subtest (`newAuthServer`), so there is no shared module-level engine to leak between clients |
| `test_golden_html.py::test_golden_html[...]` (10 pages) | No Go HTML-golden twin: the goldens pinned the pre-redesign Python markup, which PR-11 replaced by design. The UI contract is now the committed screenshot sets (`docs/screenshots/after/`, refreshed by `tools/screenshots/run.py`) with the harness's `scrollWidth == innerWidth` assertion at 320/360/768/1280, and the page-level functional tests above assert content, controls and copy in HTML |

## Re-running the matrix

```powershell
$env:PATH = "C:\Program Files\Go\bin;" + $env:PATH
go test ./...                                   # every row above
go test ./internal/http -run 'TestRoleMatrix|TestRouteMinimums' -v
go test -race ./internal/http -run 'TestAttendanceDuplicateRace|TestDuplicateStorm'
```

The screenshot set is regenerated (and can be subset with `--only`) with:

```powershell
python tools/screenshots/run.py --only dashboard,event-detail
```
