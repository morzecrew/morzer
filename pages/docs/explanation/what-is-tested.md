---
title: What is tested
icon: lucide/shield-check
summary: Every security property this project claims, and the test that fails when it stops holding
---

# What is tested

This project makes security claims. A release is refused unless its images are
digest-pinned; secrets are encrypted at rest and rendered `0400` into tmpfs;
archive extraction cannot escape its root; no secret value reaches a log, a
journal entry or an argument vector; no flag disables TLS verification.

Each of those is a claim about behaviour, and behaviour that nothing checks is a
claim about intent. The table below names, for every one, the test that fails
when it stops being true.

**The table is gated.** `just docs-check` fails when a row names a test that
does not exist, so a test deleted or renamed breaks the build rather than
quietly leaving a claim unbacked.

## The claims

### Secrets

| Claim | Test |
| --- | --- |
| A secret value never reaches a log line, by any route: the message, an attribute, a group, an error, a `Stringer`, a struct, or a recovered panic | `TestASecretIsScrubbedFromEveryRoute` |
| Nor through a logger built with `.With(...)`, which carries its attributes into every later line | `TestASecretCapturedByWithIsScrubbed` |
| Nor through a group | `TestASecretUnderWithGroupIsScrubbed` |
| A secret cannot be printed by accident: the type has no usable `String` | `TestSecretRedactionIsStructural` |
| No secret value reaches the operation journal | `TestSecretsNeverReachTheJournal` |
| `secret list` prints names and fingerprints, never values — in any output mode | `TestSecretListNeverPrintsAValue` |
| Editing secrets leaves no plaintext behind, however the editor exits | `TestSecretEditLeavesNoPlaintextBehind` |
| A failed editor session is cleaned up | `TestSecretEditCleansUpAfterAFailedEditor` |
| Every value in a secret set is registered for scrubbing, not just the first | `TestRegisterSetTakesEveryValueInASecretSet` |
| `doctor` reports a render directory that is not memory-backed | `TestIsEphemeralFilesystem` |
| A secret a hook prints is scrubbed from its output and from the error | `TestSecretsAreScrubbedFromHookOutput` |

### The age identity and its recipients

The identity is the only thing that can read the encrypted state, so every
operation that could destroy or weaken it is a refusal.

| Claim | Test |
| --- | --- |
| A generated identity is `0400` in a `0700` directory, and never widened | `TestGenerateIdentityWritesAKeyNobodyElseCanRead` |
| An identity that exists but cannot be parsed is never replaced | `TestEnsureIdentityRefusesToReplaceOneItCannotParse` |
| A failed decryption says which of three problems it is: a wrong key, a missing identity, or something else | `TestDecryptionFailuresAreClassifiedByRemedy` |
| A failed encryption never replaces the existing state with something half-written | `TestEncryptionFailuresAreReported` |
| A secret the release stopped declaring is removed from the render directory, not left where the product can read it | `TestRenderingRemovesWhatNoDeclarationBacks` |
| Walking away from the recovery question generates a key rather than waiving one | `TestEndOfInputDoesNotCancelInAccessibleMode` |
| Creating an identity twice returns the first, never a second key | `TestEnsureIdentityIsIdempotent` |
| A malformed recipient is refused before it reaches the file | `TestValidateRecipient` |
| Re-encrypting validates every key before rewriting anything | `TestReencryptForValidatesEveryKeyBeforeTouchingAnything` |
| The machine's own key is identified by comparison, not by a sidecar that could be edited | `TestRecipientsIdentifiesTheMachineKeyByComparison` |
| An import that could not be decrypted is refused before it overwrites the state | `TestImportRefusesAnythingItCannotVouchFor` |
| Imported state is written `0600` | `TestImportWritesTheStateAtSixHundred` |

### Releases and verification

| Claim | Test |
| --- | --- |
| An image that is not pinned by digest is refused at load | `TestImagesMustBePinnedByDigest` |
| A bundle whose contents do not match their digest is refused | `TestOCIRefusesABlobThatDoesNotMatchItsDigest` |
| `require_signature` with no key is refused, because no bundle could satisfy it | `TestRequireSignatureWithoutKeysIsRefusedAtLoad` |
| The manifest's pinned images are what actually runs | `TestApplyPullsTheImagesTheManifestPins` |
| A file *added* to a signed bundle is refused, though the signature still verifies: `SHA256SUMS` must cover the whole tree | `TestSignatureVerification` |
| A hook result the manager cannot read fails the hook rather than silently losing the schema it reported | `TestAMistypedSchemaVersionIsRefusedRatherThanLost` |

### Filesystem containment

| Claim | Test |
| --- | --- |
| A path in a bundle cannot escape the release root | `TestPathsMayNotEscapeTheReleaseRoot` |
| Nor can a write from inside a root | `TestWriteFileInStaysInsideItsRoot` |
| Extracted files get normalised modes, not the archive's | `TestArchiveExtractionNormalisesModes` |
| A directory that exists with the wrong permissions is corrected | `TestMkdirExactSetsTheModeEvenWhenTheDirectoryExists` |
| A wrong mode is reported to `doctor`, not raised as a failure of `doctor` | `TestCheckModeReportsRatherThanFails` |
| Rendered secrets are overwritten before removal | `TestRemoveWithOverwriteClearsEveryFile` |
| A bundle containing a symlink or a device node is refused, not partially copied | `TestCopyTreeRefusesEverythingThatIsNotAFileOrADirectory` |
| A bundle cannot exhaust the disk or the inode table before anything validates it | `TestCopyTreeEnforcesItsLimits` |
| Every way an archive can be hostile — an escaping path, a link, a device node, a count or a size — is refused by name | `TestEveryWayAnArchiveCanBeHostileIsRefused` |
| An archive's own modes are normalised, never trusted | `TestArchiveModesAreNormalisedNotTrusted` |
| A `Secret` cannot serialise its value, even inside a struct somebody marshals without thinking | `TestASecretNeverSerialisesItsValue` |
| The content digest covers paths, contents and the executable bit — but not the umask | `TestDigestTreeCoversPathsModesAndContents` |
| A hook is resolved inside the release, never from `PATH` | `TestAHookPathCannotEscapeTheRelease` |
| A hook that arrives without the executable bit is a broken bundle, named as one | `TestAHookWithoutTheExecutableBitIsRefused` |
| A hook's timeout reaches the whole process group, so nothing survives it | `TestATimeoutReachesTheWholeProcessGroup` |
| A template is opened through the release root, so a symlink out of a directory-sourced bundle cannot be rendered into a config file | `TestATemplateSymlinkOutOfTheBundleIsRefused` |
| An identity file the parser refuses is named, never quoted: the line it could not read is a private key | `TestAnUnusableIdentityIsNamedWithoutBeingQuoted` |

### Refusals

The commands that refuse are the ones that protect data, so each refusal is
asserted by *which* refusal fires — not merely that something failed.

| Claim | Test |
| --- | --- |
| A restore requires both `--force` and the installation id typed out | `TestRestoreRefusesWithoutTheTypedConfirmation` |
| A parameter the release does not declare is refused by name | `TestConfigRefusesWhatTheReleaseDoesNotDeclare` |
| A signature policy nothing could satisfy is refused before anything is created | `TestInitRefusesAPolicyNothingCouldSatisfy` |
| An installation is never silently reconfigured by a second `init` | `TestInitCreatesAnInstallationAndRefusesASecond` |
| A mistyped command is a usage error, not an internal one | `TestUnknownInputIsAUsageErrorNotABug` |
| An export only the exporting machine could read is refused: that is not a recovery plan | `TestExportRefusesWhenNothingElseCouldReadIt` |
| A recovered machine keeps the original installation id, or every backup it holds belongs to somebody else | `TestARecoveredMachineKeepsTheOriginalIdentity` |
| Generating a recovery key does not by itself grant it access | `TestSecretRecipientsAddAndRemove` |
| A secret value never reaches argv: stdin is the only channel | `TestAPipedSecretIsTakenWhole` |
| A value larger than a megabyte on stdin is refused rather than read | `TestAnUnreasonablyLargeValueIsRefused` |
| `secret edit` says it needs a terminal rather than hanging without one | `TestSecretEditRefusesWithoutATerminal` |
| A rollback with no previous release is refused rather than guessed at | `TestRollbackWithNothingToRollBackTo` |
| A second operation cannot run against one installation, and is told who holds the lock | `TestTheRefusalNamesWhoHoldsItAndForHowLong` |
| A lock record left by a killed process is not reported as a live holder | `TestAStaleRecordIsNotReportedAsAHolder` |
| A facts run whose process was killed with SIGKILL is recorded as interrupted by the next operation that takes the lock, and holds nothing back | `TestATaskKilledMidRunIsInterruptedWhenTheLockIsNextTaken` |
| A running task is left alone while its process may still be alive, and so is an operator's task, whose container may outlive it, and any operation that is not a task | `TestARunningTaskWhoseHolderMayBeAliveStillRefuses`, `TestAnOperatorsTaskIsNotInterruptedForItsKilledHolder`, `TestOnlyATaskIsInterruptedForItsKilledHolder` |
| Removing the last recipient, or this machine's own, is refused | `TestReencryptForRefusesAnEmptyRecipientSet` |
| An installation written by a newer manager is refused, not silently downgraded | `TestAnInstallationFromANewerManagerIsRefusedClearly` |

### Backups, against a real database

A backup that has never been restored is a hope. These run `pg_dump` and
`psql` against a real Postgres, drop the rows in between, and query them back.

| Claim | Test |
| --- | --- |
| A backup taken by the manager can be restored, and the rows come back | `TestABackupOfARealDatabaseCanBeRestored` |
| A corrupt backup is refused before it reaches a live database | `TestARestoreIsRefusedWhenTheBackupIsCorrupt` |
| A backup belonging to another installation is refused by name | `TestARestoreIsRefusedAcrossInstallations` |
| A failed backup leaves nothing a later restore could mistake for one | `TestAFailedBackupLeavesNothingBehind` |
| A hook cannot record an artifact outside the backup directory | `TestAHookThatWritesOutsideTheBackupDirectoryIsRefused` |
| Nothing in a backup is readable without a key except its manifest | `TestABackupOfARealDatabaseCanBeRestored` |
| A backup is readable by every recipient of the deployment's secrets, and by nobody else | `TestEveryRecipientCanOpenIt` |
| A backup altered by one bit is refused rather than decrypted into altered data | `TestAlteredCiphertextIsRefusedRatherThanDecrypted` |
| A truncated backup — an interrupted upload — is refused | `TestTruncatedCiphertextIsRefused` |
| A backup is never written in plaintext because the recipient list was unavailable | `TestEncryptingToNobodyIsRefused` |
| An installation with no secret state backs up for the machine's key, and one whose state names nobody is refused | `TestAReleaseWithNoSecretsAndNoRecoveryKeyStillBacksUp` |
| A backup taken before backups were encrypted still restores | `TestASchemaOneBackupStillRestores` |
| A backup taken before components were compressed still restores | `TestASchemaFourBackupStillRestores` |
| Retention never removes the only copy, whatever the policy says | `TestPruneNeverRemovesTheOnlyCopy` |
| Retention keeps the reasons it was told to keep | `TestPruneKeepsTheReasonsItWasToldTo` |

### Volumes

The manager reads the project's named volumes itself, which is the part a backup
hook usually forgets. These claims are about what that copy is worth and what it
is allowed to cost.

| Claim | Test |
| --- | --- |
| **A volume destroyed entirely comes back from a backup, against real Docker** | `TestAVolumeSurvivesBeingDestroyedAndRestored` |
| A restored volume matches the backup exactly, rather than merging with what was there | `TestARestoredVolumeMatchesTheBackupExactly` |
| A volume tarball is encrypted, and the files in it do not appear in the backup | `TestARealVolumeTarballIsEncrypted` |
| **A volume the release has not declared safe is read with its services stopped** | `TestAColdVolumeIsReadWithItsServicesStopped` |
| A volume is only ever read live because the release declared `consistency: hot` | `TestHotIsOnlyEverWhatTheManifestDeclared` |
| **Restoring into a volume is refused while a service that mounts it runs, named by service** | `TestRestoringIntoARunningVolumeIsRefusedByName` |
| **A paused container counts as holding the volume open, for the restore refusal and for the capture** | `TestRestoringIntoAPausedVolumeIsRefused` |
| A paused service is stopped before its volume is read, so `cold` means cold | `TestAPausedServiceIsStoppedBeforeItsVolumeIsRead` |
| A backup that captured nothing is refused, even when volumes were in scope | `TestABackupWithNothingCapturedIsRefusedEvenWhenVolumesWereInScope` |
| The two service-state predicates are conservative in opposite directions, so an unknown state refuses a restore and is never stopped | `TestTheTwoServiceStatePredicatesAreConservativeInOppositeDirections` |
| An unhealthy container still counts as holding its volume open | `TestAnUnhealthyServiceStillOccupiesItsVolume` |
| **After `Stop`, every runtime reports a state the manager reads as having released its volumes** — asserted against the fake and real Docker from one suite | `TestRuntimeContract_Compose/stop_releases_the_volumes_without_removing_the_services` |
| `Stop` halts without removing, so `Start` has something to put back | `TestRuntimeContract_Compose/start_puts_back_what_stop_halted` |
| Every runtime reports its volumes sorted, so two backups of an unchanged project record the same order | `TestRuntimeContract_Compose/the_project's_volumes_are_reported_sorted` |
| A tarball a runtime produced is accepted by the same runtime, and is not empty | `TestRuntimeContract_Compose/a_captured_volume_restores_byte_for_byte` |
| The helper container cannot write into the volume it is reading | `TestTheHelperCannotWriteIntoTheVolumeItIsReading` |
| A bind mount is reported and never captured, so nobody is silently short a mount | `TestABindMountIsReportedAndNeverCaptured` |
| A release cannot name a volume whose name would write outside the backup directory | `TestAVolumeNameThatWouldEscapeTheBackupIsRefused` |
| The helper is read-only on the source and has no network, asserted on the argv that enforces it | `TestAVolumeIsReadThroughAReadOnlyMount` |
| Resuming a stack after a backup uses `stop`/`start`, so a backup never recreates a container | `TestQuiescingUsesStopAndStartRatherThanDownAndUp` |
| A restore scoped away from volumes does not decrypt them | `TestARestoreScopedAwayFromVolumesDoesNotTouchThem` |
| A tar stream survives the pipe intact, rather than being re-terminated by a line scanner | `TestStdoutReceivesBytesTheLineScannerWouldHaveMangled` |
| **A disk that fills mid-capture fails the command rather than storing a truncated tarball** | `TestAWriteFailureFailsTheCommandThatSucceeded` |
| `--no-downtime` skips a volume and records it, rather than quietly taking a hot copy | `TestNoDowntimeSkipsRatherThanCapturingHot` |
| A backup that would not fit is refused before anything is written or stopped, naming both figures | `TestABackupThatWillNotFitIsRefusedBeforeAnythingIsWritten` |
| A failed capture starts the services back up, so a backup never becomes an outage | `TestAFailedCaptureStillStartsTheServicesBackUp` |
| A backup of an already-stopped deployment succeeds, and does not start what nobody had running | `TestABackupOfAStoppedDeploymentSucceeds` |
| An absent helper image fails with the command to pull it, not a Docker error | `TestAMissingHelperImageFailsWithThePullCommand` |
| A release with no backup hook still produces a restorable backup | `TestAReleaseWithNoBackupHookStillProducesABackup` |
| A backup with nothing in it is still a refusal | `TestABackupWithNoHookAndNoVolumesIsRefused` |
| The manifest records what was captured, how, and what was not | `TestARealProjectsStorageIsRecordedAccurately` |
| A backup holding volumes declares a schema an older manager refuses rather than half-restores | `TestAVolumeBackupDeclaresASchemaAnOlderManagerRefuses` |

### Compressed backups

Every component but the export is compressed before it is encrypted, and how
large it is uncompressed is a figure in a manifest somebody else may have
written.

| Claim | Test |
| --- | --- |
| A compressed backup restores byte for byte: the hook's dump, every volume, the configuration | `TestEveryComponentARestoreStagesIsStoredCompressed` |
| A component that inflates past its record is refused before it fills the disk, and nothing is restored | `TestAComponentThatInflatesPastItsRecordIsRefused` |
| A component whose stream asks for a window over 64 MiB is refused before it is decoded | `TestAComponentAskingForAWindowOverTheCapIsRefused` |
| A restore that will not fit is refused before it stages anything, naming both figures | `TestARestoreThatWillNotFitIsRefusedBeforeItStagesAnything` |
| A restore that will not fit is refused before the services stop, each part it stages checked on its own | `TestARestoreThatWillNotFitIsRefusedWithTheProductStillUp` |
| A backup from a newer manager is refused by version, by `restore` and by `backup verify` | `TestABackupFromANewerManagerIsRefusedByVersion` |

### Backups that leave the machine

A backup on the disk it protects is not a backup. These claims are about the
copy that survives the machine — and about what happens when it does not
arrive.

| Claim | Test |
| --- | --- |
| A backup pushed to any target comes back byte for byte | `TestBackupTargetContract_LocalDir/a pushed backup comes back byte for byte` |
| **A backup that did not arrive fails the operation** | `TestAFailedPushFailsTheBackup` |
| A failed push keeps the backup it took, so the operator is never worse off for having configured a target | `TestAFailedPushKeepsTheBackupItTook` |
| A failed push keeps the copies that landed whole, and cleans up only the target that failed | `TestAFailedPushKeepsWhatLandedWhole` |
| Doctor reports a backup that reached one target but not another | `TestDoctorReportsABackupThatReachedOnlyOneTarget` |
| A fetch is verified before it is promoted, with or without a release installed to verify it | `TestAFetchedBackupIsVerifiedWithNoReleaseInstalled` |
| A transfer interrupted halfway leaves something nobody can restore, rather than something they can | `TestAnInterruptedPushLeavesNothingRestorable` |
| Only what the manifest names is uploaded, so an interrupted restore's plaintext never reaches a target | `TestBackupTargetContract_LocalDir/only what the manifest names is pushed` |
| **An SSH target whose host key is not the pinned one is refused** | `TestSSHRefusesAHostKeyThatIsNotThePinnedOne` |
| An SSH target that pins no host key at all is refused, and there is no flag that does not | `TestSSHRefusesATargetWithNoHostKeyPinned` |
| A pinned host key does not fail against a server that also has other key types | `TestThePinDecidesWhichAlgorithmsAreOffered` |
| A target URL carrying a password is refused before it reaches installation.yaml | `TestATargetURLIsRefusedWhenItCarriesAPassword` |
| A target's credentials are registered for redaction before anything can print them | `TestACredentialNeverReachesTheJournalOrALogLine` |
| A backup on a target is ciphertext apart from its manifest | `TestABackupOnATargetIsUnreadableWithoutAKey` |
| A backup can be listed from a target by a machine that holds no key | `TestRecoveryFetchesTheBackupFromATarget` |
| A destroyed machine is rebuilt from an export, an offline key, and a target — nothing copied by hand | `TestRecoveryFetchesTheBackupFromATarget` |
| A component path in a manifest cannot decide what a fetch writes outside its destination | `TestAFetchCannotBeToldToWriteOutsideItsDestination` |
| `doctor` fails when a backup never reached a target | `TestDoctorReportsABackupThatNeverLeftTheMachine` |

### The runtime boundary

| Claim | Test |
| --- | --- |
| Only declared parameters reach a Compose file; the invoking shell's environment does not | `TestComposeDoesNotInheritTheOperatorsEnvironment` |
| A parameter cannot shadow a variable the manager owns | `TestAParameterCannotShadowAManagedVariable` |
| The Compose interpolation ABI is exactly what is documented | `TestTheComposeABIMatchesItsDeclaration` |
| The template render context is exactly what is documented, and does not expose the process environment | `TestTheTemplateContextMatchesItsDocumentation` |
| A published port, its conflict check and its health probe all follow one value | `TestAChangedPortMovesEverythingTogether` |
| A `down` run by a compensation preserves the volume; only the explicit flag removes it — checked against real Docker | `TestComposeDownKeepsTheVolumeAndDownWithVolumesDoesNot` |
| A failed configuration change is unwound, so the recorded value never describes a container that does not exist | `TestConfigSetReportsARuntimeThatWillNotRecreate` |
| A failed step stops the operation and the exit code says whether the system was put back | `TestEveryPortFailureStopsApply` |

### Health and reporting

| Claim | Test |
| --- | --- |
| A service that is up but not ready is reported unhealthy | `TestHTTPProbeReportsWhatTheServerDid` |
| A refused connection is a result an operator can read, not a wall of syscall errors | `TestHTTPProbeOnNothingListening` |
| A probe that never answers times out rather than hanging an `apply` | `TestHTTPProbeTimesOutRatherThanHanging` |
| Rich output never carries information plain output omits | `TestRichNeverShowsWhatPlainDoesNot` |
| Output mode is resolved by the documented table | `TestResolveModeFollowsItsDocumentedTable` |
| A service that is up but not ready is reported unhealthy by a real web server too | `TestHTTPProbeAgainstCaddy` |
| A service that takes seconds to start is waited for, not failed | `TestWaitReadyAgainstAServiceThatStartsSlowly` |
| A service that never comes up is named in the refusal, with what it last said | `TestWaitReadyTimesOutNamingWhatNeverCameUp` |
| One broken probe never hides the state of the others | `TestCheckOnceKeepsGoingWhenOneProberIsBroken` |
| A converged service is not re-probed every two seconds while the rest start | `TestWaitReadyStopsReprobingWhatAlreadyPassed` |
| `doctor` works on a machine where every adapter is broken — the only kind anyone runs it on | `TestDoctorSurvivesEveryAdapterBeingBroken` |
| An absent healthcheck reads as "no probe", not as "unhealthy" — against real Docker | `TestComposeStatusReportsRealHealth` |
| A journal line half-written by a crash does not make `status` unusable | `TestACorruptFinalJournalLineIsDiscardedNotFatal` |
| Reading the journal takes memory for its operations, not for every line they wrote | `TestReadingTheJournalCostsItsOperationsNotItsLines` |
| Reading the journal gives what decoding every line gives, read whole or as it is appended to | `TestAReadGivesWhatDecodingEveryLineGives` |
| An operation flagged for a human blocks `apply` until it is cleared | `TestAnUnfinishedOperationBlocksANewOne` |
| A crash mid-operation leaves a journal `--resume` continues from | `TestResumeStartsFromTheStepThatDidNotFinish` |
| Every waiter behind the port waits until the context expires rather than giving up early — the fake included | `TestHealthWaiterContract_Fake` |
| The same suite holds the real waiter and the real HTTP prober to it | `TestHealthWaiterContract_HTTP` |
| The backup fake's on-disk layout, verification and retention are the engine's, checked rather than mirrored by hand | `TestBackupEngineContract_Fake` |
| A parameter the new release stopped declaring is reported and retired, not left to refuse every later command | `TestUpdateRetiresAParameterTheNewReleaseDropped` |

### On a Mac

| Claim | Test |
| --- | --- |
| The user a Mac's containers reach files as is the one who owns Docker Desktop's socket | `TestTheEngineUserIsTheSocketsOwner` |
| A container on a Mac reads the configuration rendered for it | `TestTheEngineUserReadsTheRenderedConfiguration` |
| With FileVault off, no render writes a secret until the setting allows it | `TestFileVaultOffRefusesEveryRenderUntilAllowed` |
| `init` refuses an unencrypted disk before it writes anything | `TestInitRefusesAnUnencryptedDiskBeforeItWritesAnything` |
| Root runs Docker Desktop's CLI only from a copy it checked | `TestDockerDesktopsCLIRunsFromACheckedCopy` |
| A copy that fails its signature check is not run | `TestACopyThatFailsItsSignatureCheckIsNotRun` |
| An ACL that lets someone else replace an entry counts as their being able to | `TestAnACLOnTheWayToTheBinaryCounts` |
| A hook waits while a plugin the CLI would find could be replaced | `TestAHookWaitsWhileAPluginTheCLIWouldFindCouldBeReplaced` |

## What a test in this table has to do

Naming a test is not enough. Each one must **fail when the property is
removed**, and each was verified that way — the behaviour was deleted, the test
was watched to fail, and the behaviour was restored.

That discipline is why this table is worth more than the coverage percentage
beside it. A test that executes a line without asserting on it raises the number
and pins nothing.

## What is *not* claimed here

Being explicit about the edges is part of the point.

- **On a Mac, no change is run against a real engine.** The hosted macOS runner
  runs the unit tests and has no Docker engine. What needs one is the
  acceptance run's, made by hand on an Apple-silicon Mac with Docker Desktop
  before each release that ships a macOS archive, and recorded in that
  release's pull request.
- **Redaction is eager on `.With`.** A value captured before its secret is
  registered is written in the clear. Not reachable today — the only call sites
  pass operation ids — and recorded as `TestRegisteringAfterWithIsAKnownLimit`
  so it is a known limit rather than a surprise.
- **A parameter's `services` list is not checked against the topology.** A
  vendor who names one tier for a value two tiers read gets a change that
  reports success and leaves one stale.
- **Cancelling the `init` wizard is not honoured in accessible mode.** huh's
  accessible renderer ignores the context and discards each field's error, so
  ctrl-D completes the form with defaults. What is asserted instead is that the
  defaults are the safe ones.
- **`ByteSize` does not round-trip decimal units.** `5GB` marshals as `4.7GiB`.
  Harmless because sizes are read from a manifest and never written back.
- **`CopyTree`'s read-side containment is asserted by construction, not by a
  test.** A bundle file swapped for a symlink between the walk's `lstat` and the
  copy's `open` used to be followed out of the tree; the copy now opens through
  an `os.Root` on the source and checks the descriptor rather than the path, so
  the swap cannot be followed. Reproducing the window needs a seam inside
  `CopyTree` that exists only for the test, and a racing test that never loses
  is a test that proves nothing — so the property is stated here and carried by
  the code, and every *visible* form (a symlink or a device node the walk can
  see) is refused by the tests above.
- **The registry probe's success path is not covered.** `docker manifest
  inspect` speaks HTTPS unless given `--insecure`, which the adapter never
  passes — a reachability probe that accepted plaintext could be answered by
  anyone on the path. A plain-HTTP registry is the only kind a test can stand
  up without reconfiguring the daemon, so only the three failure
  classifications are asserted.
- **Overwriting before deletion is meaningful on tmpfs and very little
  elsewhere.** The function's own documentation says so; the test asserts the
  files are overwritten and gone, not that the bytes are unrecoverable.
- **Coverage is not proof.** See
  [the testing levels](https://github.com/morzecrew/morzer/blob/main/CONTRIBUTING.md)
  for what each suite does and does not reach.
