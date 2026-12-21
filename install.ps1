<#
.SYNOPSIS
Install a published morzer release on Windows.

.DESCRIPTION
Run from a PowerShell opened with Run as administrator:

    irm https://morzecrew.github.io/morzer/install.ps1 -OutFile install.ps1
    powershell -NoProfile -ExecutionPolicy Bypass -File install.ps1 -Version 1.4.0

It creates %ProgramData%\morzer with the access list morzer needs before
anything else, or refuses one that anyone but SYSTEM and Administrators can
write. It downloads the release's zip and SHA256SUMS, checks the zip's line,
checks the signature over SHA256SUMS when minisign is on PATH, runs the binary
once, and installs it as %ProgramFiles%\morzer\morzer.exe. RFC 0079 is the
design; install.sh is the same script for Linux and macOS.

A morzer.exe already in place is moved aside to morzer.exe.old and the new one
renamed in. A scheduled task whose trigger fires between the two renames finds
no morzer.exe and does not start, and this script does not catch it up, as
morzer self-update does: it waits for its next trigger. To start each task
that came due meanwhile, run this for each installation from the same
terminal, which converges it and then runs the catch-up:

    morzer --product <product> apply --startup

.PARAMETER Version
Release to install. Default: the latest published release. MORZER_VERSION is
read when this is absent.

.PARAMETER Dir
Folder to install morzer.exe into. Default: %ProgramFiles%\morzer.
MORZER_INSTALL_DIR is read when this is absent. A folder anyone but SYSTEM and
Administrators can write, or that sits in a folder they could replace, is
refused.

.PARAMETER Digest
Expected checksum of the archive, as sha256:HEX. Checked before SHA256SUMS; a
mismatch is fatal.

.PARAMETER RequireSignature
Refuse to install when minisign is absent or the signature does not verify.

.PARAMETER NoVerifySignature
Skip the signature check, and say so.

.PARAMETER NoModifyPath
Never edit the machine's PATH; print what to add.

.PARAMETER PrintOnly
Print what was detected and what would happen; change nothing.
#>
[CmdletBinding()]
param(
    [string]$Version = $env:MORZER_VERSION,
    [string]$Dir = $env:MORZER_INSTALL_DIR,
    [string]$Digest,
    [switch]$RequireSignature,
    [switch]$NoVerifySignature,
    [switch]$NoModifyPath,
    [switch]$PrintOnly
)

Set-StrictMode -Version 3.0
$ErrorActionPreference = 'Stop'
# Windows PowerShell draws a progress bar per downloaded block, which makes a
# download many times slower.
$ProgressPreference = 'SilentlyContinue'

$Repo = 'morzecrew/morzer'
$Api = "https://api.github.com/repos/$Repo"
$Download = "https://github.com/$Repo/releases/download"

# The signing key, embedded rather than fetched, as install.sh embeds it: a
# script that downloads the key it verifies against has verified nothing. It
# is morzer.pub at the repository root, byte for byte, and a test asserts it.
$PubKey = @'
untrusted comment: minisign public key 6244CB37DB91DD52
RWRS3ZHbN8tEYuF9Se2e+JzQMiUCoLbABbJtzSxBThI/U4Bhw+AR+IbQ
'@

# The machine's tree as RFC 0079 decision 2 makes it: owned by Administrators,
# inheritance off, full control for SYSTEM and Administrators alone. The string
# morzer's own init creates it with; a test asserts the two agree.
$RootSddl = 'O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)'
$Root = Join-Path ([Environment]::GetFolderPath('CommonApplicationData')) 'morzer'

# Where the machine's PATH lives: read raw and written back as REG_EXPAND_SZ,
# so the %SystemRoot% entries in it stay as they were.
$PathHive = [Microsoft.Win32.Registry]::LocalMachine
$PathKey = 'SYSTEM\CurrentControlSet\Control\Session Manager\Environment'

$Trusted = @('S-1-5-18', 'S-1-5-32-544') # SYSTEM, Administrators
# And TrustedInstaller, which Windows gives every folder under Program Files.
$Installer = 'S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464'
# Every right decision 2 refuses to anyone else on the tree: write, add a file
# or folder, extended attributes, delete a child, attributes, delete, change
# permissions, take ownership, and the generic all and write.
$AnyWrite = 0x2 -bor 0x4 -bor 0x10 -bor 0x40 -bor 0x100 -bor 0x10000 -bor 0x40000 -bor 0x80000 -bor 0x10000000 -bor 0x40000000
# What lets someone else replace a folder above it, or what it holds, as
# morzer's own check reads it (decision 30): delete a child, delete, change
# permissions, take ownership, and the generic all and write.
$AnyReplace = 0x40 -bor 0x10000 -bor 0x40000 -bor 0x80000 -bor 0x10000000 -bor 0x40000000
$CreatorOwner = 'S-1-3-0'

# Narration goes to stderr; stdout carries only what a caller would capture:
# the -PrintOnly report and the final summary.
function Note([string]$Message) { [Console]::Error.WriteLine($Message) }
function Warn([string]$Message) { [Console]::Error.WriteLine("warning: $Message") }
function Report([string]$Message) { [Console]::Out.WriteLine($Message) }

# Fail ends the install. A throw rather than exit: run as a script block in an
# operator's own session, exit would close that session.
function Fail([string]$Message) { throw [System.Exception]::new($Message) }

# Fetch downloads $Url to $OutFile, refusing a redirect off https, where a
# checksum served beside the file it describes would no longer help.
# PowerShell 7 follows no redirect from https to http. Windows PowerShell
# does, and back again, so there each redirect is followed here and every
# hop checked, not only the one the download ends on.
function Fetch([string]$Url, [string]$OutFile) {
    $uri = [Uri]$Url
    $hops = if ($PSVersionTable.PSEdition -eq 'Core') { @{} } else { @{ MaximumRedirection = 0; ErrorAction = 'SilentlyContinue' } }
    for ($hop = 0; ; $hop++) {
        if ($uri.Scheme -ne 'https') {
            Remove-Item -LiteralPath $OutFile -Force -ErrorAction SilentlyContinue
            throw "$Url was redirected to $uri, which is not https"
        }
        if ($hop -gt 5) { throw "$Url was redirected more than 5 times" }
        $response = Invoke-WebRequest -UseBasicParsing -Uri $uri -OutFile $OutFile -PassThru @hops
        $status = [int]$response.StatusCode
        if ($status -lt 300 -or $status -ge 400) { break }
        $uri = [Uri]::new($uri, [string]$response.Headers['Location'])
    }
    $final = if ($response.BaseResponse.PSObject.Properties['ResponseUri']) {
        $response.BaseResponse.ResponseUri
    } else {
        $response.BaseResponse.RequestMessage.RequestUri
    }
    if ($final.Scheme -ne 'https') {
        Remove-Item -LiteralPath $OutFile -Force
        throw "$Url was redirected to $final, which is not https"
    }
}

# SumsDigestOf is the digest SHA256SUMS gives a name, compared as a field, not
# matched as a pattern: an archive name is full of dots.
function SumsDigestOf([string]$Sums, [string]$Name) {
    foreach ($line in Get-Content -LiteralPath $Sums) {
        $fields = $line.Trim() -split '\s+', 2
        if ($fields.Count -eq 2 -and $fields[1].TrimStart('*') -ceq $Name) { return $fields[0].ToLowerInvariant() }
    }
    return ''
}

# FolderProblem says why the folder at $Path must not be used, or nothing when
# it may: a folder, not a link, owned by one of $Allowed, and no one else with
# any right to write it, add to it or change it, nor to write what is made in
# it. -Protected also asks for inheritance off, as the tree's root has
# (decision 2). -Above judges a folder that holds it instead: no one else may
# replace it or what it holds. -Held judges a file or folder the install
# folder already holds as the folder is judged. The folders inside the tree
# are morzer's to check, which every command does.
function FolderProblem([string]$Path, [string[]]$Allowed, [switch]$Protected, [switch]$Above, [switch]$Held) {
    $item = Get-Item -LiteralPath $Path -Force
    if (-not $item.PSIsContainer -and -not $Held) { return 'is not a folder' }
    if (($item.Attributes -band [IO.FileAttributes]::ReparsePoint) -ne 0) { return 'is a link or junction' }
    $acl = Get-Acl -LiteralPath $Path
    $owner = $acl.GetOwner([Security.Principal.SecurityIdentifier]).Value
    if ($Allowed -notcontains $owner) { return "is owned by $($acl.Owner)" }
    if ($Protected -and -not $acl.AreAccessRulesProtected) { return 'inherits its permissions' }
    $mask = if ($Above) { $AnyReplace } else { $AnyWrite }
    foreach ($rule in $acl.GetAccessRules($true, $true, [Security.Principal.SecurityIdentifier])) {
        if ($rule.AccessControlType -ne 'Allow' -or $Allowed -contains $rule.IdentityReference.Value) { continue }
        # A rule only for what is made inside: what it gives reaches the
        # files made here, sops.exe among them, except CREATOR OWNER's,
        # which goes to the administrator who makes them. Above, the
        # folders it reaches are judged as they are.
        if (($rule.PropagationFlags -band [Security.AccessControl.PropagationFlags]::InheritOnly) -ne 0 -and
            ($Above -or $rule.IdentityReference.Value -eq $CreatorOwner)) { continue }
        if (([int64]$rule.FileSystemRights -band $mask) -ne 0) {
            $who = try { $rule.IdentityReference.Translate([Security.Principal.NTAccount]).Value } catch { $rule.IdentityReference.Value }
            if ($Above) { return "can be replaced by $who" }
            return "can be written by $who"
        }
    }
    return ''
}

# AssertInstallDir refuses an install folder anyone but SYSTEM, Administrators
# and TrustedInstaller can write. It goes on the machine PATH, and morzer looks
# for sops.exe in it before anywhere else, so whoever could add a file to it
# would choose what a task running as SYSTEM runs (decision 24).
function AssertInstallDir {
    $why = FolderProblem $Dir ($Trusted + $Installer)
    # And what it already holds, sops.exe say, which a rule of its own may
    # let others write.
    if (-not $why) {
        foreach ($child in Get-ChildItem -LiteralPath $Dir -Force) {
            $held = FolderProblem $child.FullName ($Trusted + $Installer) -Held
            if ($held) { $why = "holds $($child.Name), which $held"; break }
        }
    }
    # And every folder above it, which whoever could replace could put
    # another folder in its place.
    for ($p = Split-Path -Parent $Dir; $p -and -not $why; $p = Split-Path -Parent $p) {
        $above = FolderProblem $p ($Trusted + $Installer) -Above
        if ($above) { $why = "is in $p, which $above" }
    }
    if ($why) {
        Fail "$Dir $why, and a task running as SYSTEM would run what is put there
       install where only SYSTEM and Administrators can write, such as $(Join-Path $ProgramFiles 'morzer'), with -Dir"
    }
}

# NewProtectedRoot creates $Root with its access list in one call, so nobody
# else can write it even for a moment (decision 2).
function NewProtectedRoot {
    $security = New-Object System.Security.AccessControl.DirectorySecurity
    $security.SetSecurityDescriptorSddlForm($RootSddl)
    $info = New-Object System.IO.DirectoryInfo $Root
    if ($PSVersionTable.PSEdition -eq 'Core') {
        [System.IO.FileSystemAclExtensions]::Create($info, $security)
    } else {
        $info.Create($security)
    }
}

# OnPath says whether $Folder is an entry of the raw machine PATH, without
# regard to case or a trailing backslash. Entries are compared as written:
# expanded here, one could name the folder through this session's variables,
# which a task running as SYSTEM does not have.
function OnPath([string]$Raw, [string]$Folder) {
    $want = $Folder.TrimEnd('\')
    foreach ($entry in $Raw -split ';') {
        if ($entry.TrimEnd('\') -ieq $want) { return $true }
    }
    return $false
}

# Broadcast tells Explorer the environment changed, so a terminal opened from
# it after this sees the new PATH.
function Broadcast {
    if (-not ('Morzer.Env' -as [type])) {
        Add-Type -Namespace Morzer -Name Env -MemberDefinition @'
[DllImport("user32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
public static extern IntPtr SendMessageTimeout(IntPtr hWnd, uint Msg, UIntPtr wParam, string lParam, uint fuFlags, uint uTimeout, out UIntPtr lpdwResult);
'@
    }
    $result = [UIntPtr]::Zero
    # HWND_BROADCAST, WM_SETTINGCHANGE, SMTO_ABORTIFHUNG, five seconds.
    [void][Morzer.Env]::SendMessageTimeout([IntPtr]0xffff, 0x1A, [UIntPtr]::Zero, 'Environment', 2, 5000, [ref]$result)
}

# LockFolder takes the lock self-update takes on the folder it replaces
# morzer.exe in, so two installs, or an install and a self-update, never
# stage and rename there at once: one byte far past the end of .lock inside
# it (RFC 0079 decision 12), held until the stream it returns is closed.
function LockFolder([string]$Folder, [string]$Target) {
    $stream = [IO.FileStream]::new((Join-Path $Folder '.lock'), [IO.FileMode]::OpenOrCreate,
        [IO.FileAccess]::ReadWrite, [IO.FileShare]'ReadWrite, Delete')
    try { $stream.Lock([long]0x7FFFFFFFFFFFFFFE, 1) }
    catch {
        $stream.Dispose()
        $cause = $_.Exception
        if ($cause.InnerException) { $cause = $cause.InnerException }
        # ERROR_LOCK_VIOLATION: another process holds it.
        if (($cause.HResult -band 0xFFFF) -eq 33) {
            Fail "another install or self-update is replacing $Target
       wait for it to finish, then run this again"
        }
        Fail "cannot lock ${Folder}: $($cause.Message)"
    }
    return $stream
}

# LockPath takes the lock every install on this machine takes around its edit
# of the machine PATH, whatever folder it installs into: the edit reads the
# value, appends and writes it back, so two at once would each drop the
# other's folder. A named mutex in the Global namespace, which every session
# shares, waited for 10 seconds; the edit holds it for milliseconds.
function LockPath([string]$Target) {
    $mutex = [Threading.Mutex]::new($false, 'Global\morzer-install-path')
    try { $held = $mutex.WaitOne(10000) }
    catch {
        $cause = $_.Exception
        if ($cause.InnerException) { $cause = $cause.InnerException }
        # An install that ended inside its edit leaves it abandoned, and
        # this one holds it now: the value is read afresh under it.
        if ($cause -isnot [Threading.AbandonedMutexException]) { $mutex.Dispose(); throw }
        $held = $true
    }
    if (-not $held) {
        $mutex.Dispose()
        Fail "$Target is in place, but another install has held the lock on the machine PATH for 10 seconds, so $Dir is not on it yet
       run this again once that install has finished"
    }
    return $mutex
}

function Main {
    # Before anything is downloaded, as install.sh does: argument order must
    # not decide whether verification happens.
    if ($RequireSignature -and $NoVerifySignature) {
        Fail '-RequireSignature and -NoVerifySignature contradict each other'
    }
    $want = ''
    if ($Digest) {
        if ($Digest -notmatch '^sha256:[0-9a-fA-F]{64}$') { Fail '-Digest must look like sha256:<hex>' }
        $want = $Digest.Substring(7).ToLowerInvariant()
    }

    $principal = New-Object Security.Principal.WindowsPrincipal ([Security.Principal.WindowsIdentity]::GetCurrent())
    $elevated = $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
    if (-not $elevated -and -not $PrintOnly) {
        Fail 'install.ps1 installs for every user, which needs an administrator: open PowerShell with Run as administrator and run it again'
    }

    # A 32-bit PowerShell on a 64-bit Windows reports x86 and keeps the
    # machine's own architecture in PROCESSOR_ARCHITEW6432.
    $machine = if ($env:PROCESSOR_ARCHITEW6432) { $env:PROCESSOR_ARCHITEW6432 } else { $env:PROCESSOR_ARCHITECTURE }
    if ($machine -ne 'AMD64') { Fail "morzer is published for Windows on amd64 alone, and this machine is $machine" }

    # The tree first, before anything is downloaded (decision 2).
    $rootState = 'absent: created now, protected'
    if ($PrintOnly) { $rootState = 'absent: would be created, protected' }
    $rootExists = Test-Path -LiteralPath $Root
    if ($rootExists -and -not $elevated) {
        # Who can write it is read by an administrator alone, as decision 2
        # leaves it; -PrintOnly runs as anyone.
        $rootState = 'exists; who can write it is read as administrator'
    } elseif ($rootExists) {
        $why = FolderProblem $Root $Trusted -Protected
        if ($why) {
            Fail "$Root $why, so morzer will not use it
       whoever could write it may have left something there: move $Root aside, check it, and run this again"
        }
        $rootState = 'exists, protected'
    } elseif (-not $PrintOnly) {
        NewProtectedRoot
        # Another process may have made it between the test and the
        # create, which then left it as it was.
        $why = FolderProblem $Root $Trusted -Protected
        if ($why) { Fail "$Root $why, so morzer will not use it" }
        Note "created $Root, writable by SYSTEM and Administrators alone"
    }

    [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
    $resolvedFrom = 'argument'
    if ($Version) {
        $Version = $Version.TrimStart('v')
    } else {
        # /releases/latest never returns a prerelease: one is installed
        # when named and never when inferred. Through Fetch, so a redirect
        # off https is refused here too: the version it names is what every
        # download after it fetches.
        $answer = [IO.Path]::GetTempFileName()
        try {
            Fetch "$Api/releases/latest" $answer
            $latest = Get-Content -Raw -Encoding UTF8 -LiteralPath $answer | ConvertFrom-Json
        } catch {
            Fail "cannot reach the release API: $($_.Exception.Message)
       name a version with -Version"
        } finally { Remove-Item -LiteralPath $answer -Force -ErrorAction SilentlyContinue }
        if (-not $latest.PSObject.Properties['tag_name'] -or -not $latest.tag_name) {
            Fail 'the release API returned no tag_name; name a version with -Version'
        }
        $Version = ([string]$latest.tag_name).TrimStart('v')
        $resolvedFrom = 'api'
    }
    # A 32-bit PowerShell sees Program Files (x86) as ProgramFiles.
    $ProgramFiles = if ($env:ProgramW6432) { $env:ProgramW6432 } else { $env:ProgramFiles }
    if (-not $Dir) { $Dir = Join-Path $ProgramFiles 'morzer' }
    # Where it goes on PATH, the folder as every terminal finds it.
    $Dir = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($Dir)
    if ($Dir.IndexOfAny([char[]]';%') -ge 0) {
        Fail "-Dir cannot hold ; or %, which the machine PATH reads as a separator and a variable: $Dir"
    }
    if (Test-Path -LiteralPath $Dir) { AssertInstallDir }
    $archive = "morzer_${Version}_windows_amd64.zip"
    $base = "$Download/v$Version"
    $target = Join-Path $Dir 'morzer.exe'

    $minisign = Get-Command minisign -ErrorAction SilentlyContinue
    $signaturePlan = 'verify with minisign'
    if ($NoVerifySignature) { $signaturePlan = 'skipped (-NoVerifySignature)' }
    elseif (-not $minisign -and $RequireSignature) { $signaturePlan = 'required, and minisign is not installed' }
    elseif (-not $minisign) { $signaturePlan = 'skipped: minisign is not installed' }

    $raw = ''
    $envKey = $PathHive.OpenSubKey($PathKey)
    if ($envKey) {
        $raw = [string]$envKey.GetValue('Path', '', [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
        $envKey.Close()
    }
    $onPath = OnPath $raw $Dir
    $pathPlan = if ($onPath) { 'already on the machine PATH' } elseif ($NoModifyPath) { 'not changed (-NoModifyPath)' } else { 'added to the machine PATH' }

    if ($PrintOnly) {
        Report "os              windows"
        Report "arch            $machine -> amd64"
        Report "elevated        $(if ($elevated) { 'yes' } else { 'no' })"
        Report "version         $Version ($resolvedFrom)"
        Report "archive         $archive"
        Report "url             $base/$archive"
        Report "install to      $target"
        Report "tree            $Root ($rootState)"
        Report "PATH            $pathPlan"
        Report "signature       $signaturePlan"
        if ($want) { Report "digest          sha256:$want (from -Digest)" }
        return
    }
    if ($RequireSignature -and -not $minisign) { Fail '-RequireSignature was given and minisign is not on PATH' }

    $work = Join-Path ([IO.Path]::GetTempPath()) ("morzer-install-" + [Guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $work | Out-Null
    $lock = $null
    try {
        Note "downloading $archive ($Version)"
        $zip = Join-Path $work $archive
        $sums = Join-Path $work 'SHA256SUMS'
        try { Fetch "$base/$archive" $zip }
        catch {
            $cause = $_.Exception.Message
            # A release with no Windows archive, as one without its
            # acceptance record has none, is told from one that is not
            # published: its checksum file is there, without the line.
            $published = $true
            try { Fetch "$base/SHA256SUMS" $sums } catch { $published = $false }
            if ($published -and -not (SumsDigestOf $sums $archive)) {
                Fail "release $Version publishes no windows/amd64 archive
       name a release that does with -Version: https://github.com/$Repo/releases"
            }
            Fail "cannot download $base/${archive}: $cause
       check the version exists: https://github.com/$Repo/releases"
        }
        $actual = (Get-FileHash -Algorithm SHA256 -LiteralPath $zip).Hash.ToLowerInvariant()

        # The caller's digest first: whoever names one is asserting
        # something about these bytes.
        if ($want) {
            if ($actual -ne $want) { Fail "-Digest does not match what was downloaded
       expected $want
       actual   $actual" }
            Note 'digest matches the one you pinned'
        }

        try { Fetch "$base/SHA256SUMS" $sums } catch { Fail "cannot download $base/SHA256SUMS" }
        # The archive's own line: SHA256SUMS covers every platform's.
        $expected = SumsDigestOf $sums $archive
        if (-not $expected) { Fail "SHA256SUMS has no line for $archive
       the release exists but does not carry this archive" }
        if ($actual -ne $expected) { Fail "checksum mismatch for $archive
       expected $expected
       actual   $actual" }
        Note 'checksum matches SHA256SUMS'

        if ($NoVerifySignature) {
            Warn 'not verifying the signature (-NoVerifySignature)'
        } elseif (-not $minisign) {
            Warn 'minisign is not installed, so the checksum file''s signature was not checked. Install minisign and run this again with -RequireSignature to make this fatal.'
        } else {
            $sig = Join-Path $work 'SHA256SUMS.minisig'
            $sigPublished = $true
            try { Fetch "$base/SHA256SUMS.minisig" $sig } catch {
                # Only the server saying it is not there means it was not
                # published: any other failure may keep it from this
                # download on purpose.
                $failure = $_
                $status = try { [int]$failure.Exception.Response.StatusCode } catch { 0 }
                if ($status -ne 404) { Fail "cannot download $base/SHA256SUMS.minisig: $($failure.Exception.Message)" }
                $sigPublished = $false
            }
            if (-not $sigPublished) {
                if ($RequireSignature) { Fail "cannot download $base/SHA256SUMS.minisig and -RequireSignature was given" }
                Warn "no signature published at $base/SHA256SUMS.minisig"
            } else {
                $pub = Join-Path $work 'morzer.pub'
                [IO.File]::WriteAllText($pub, $PubKey)
                $log = & $minisign.Source -Vm $sums -p $pub 2>&1
                if ($LASTEXITCODE -ne 0) {
                    $log | ForEach-Object { Note "       $_" }
                    Fail "the signature does not verify against the key this script carries.
       That means the release was signed by a different key than the one
       this script was published with. Stop and check the release page
       before installing anything: https://github.com/$Repo/releases"
                }
                Note 'signature verifies against the key this script carries'
            }
        }

        $unpacked = Join-Path $work 'unpacked'
        Expand-Archive -LiteralPath $zip -DestinationPath $unpacked
        $binary = Join-Path $unpacked 'morzer.exe'
        if (-not (Test-Path -LiteralPath $binary -PathType Leaf)) { Fail 'the archive does not contain morzer.exe' }

        # A correct download of the wrong thing is what a checksum from the
        # same place cannot catch.
        $reported = try { (& $binary version 2>$null | Select-Object -First 1) } catch { '' }
        if (-not $reported) { Fail 'the downloaded binary does not run on this machine' }
        if (-not ([string]$reported).Contains($Version)) { Fail "the downloaded binary reports ""$reported"", not $Version" }

        if (Test-Path -LiteralPath $target) {
            $existing = Get-Item -LiteralPath $target -Force
            if (($existing.Attributes -band [IO.FileAttributes]::ReparsePoint) -ne 0) {
                Fail "$target is a link; refusing to write through it. Remove it, or install somewhere else with -Dir."
            }
            if ($existing.PSIsContainer) { Fail "$target exists and is not a file. Install somewhere else with -Dir." }
        }
        if (-not (Test-Path -LiteralPath $Dir)) { New-Item -ItemType Directory -Path $Dir | Out-Null }
        AssertInstallDir
        # Held through the PATH edit.
        $lock = LockFolder $Dir $target

        # Beside the target, then in place by renames within one folder.
        # Windows renames a running executable but never replaces it, so
        # one already there is moved aside first, as self-update does (RFC
        # 0079 decision 8); morzer removes the one aside at its next start.
        $staged = Join-Path $Dir ".morzer.install.$PID.exe"
        Copy-Item -LiteralPath $binary -Destination $staged
        $old = "$target.old"
        if (Test-Path -LiteralPath $target) {
            if (Test-Path -LiteralPath $old) {
                try { Remove-Item -LiteralPath $old -Force }
                catch {
                    Remove-Item -LiteralPath $staged -Force
                    Fail "cannot remove $old, which the last update moved aside: a manager started before it is still running it. Wait for it to end, then run this again."
                }
            }
            Move-Item -LiteralPath $target -Destination $old
            try { Move-Item -LiteralPath $staged -Destination $target }
            catch {
                $cause = $_.Exception.Message
                try { Move-Item -LiteralPath $old -Destination $target }
                catch {
                    Fail "cannot put the new morzer.exe at $target, nor the old one back from ${old}: $cause
       no task can start the manager until one is back: rename $old to morzer.exe, or run this again. The new binary is $staged"
                }
                Remove-Item -LiteralPath $staged -Force
                Fail "cannot put the new morzer.exe at ${target}: $cause; the one it replaced is back in place"
            }
            # Removed now when nothing runs it; otherwise at morzer's next start.
            try { Remove-Item -LiteralPath $old -Force } catch { }
        } else {
            # A first install, or the one after power was lost between the
            # two renames, which left only the one aside.
            Move-Item -LiteralPath $staged -Destination $target
            try { Remove-Item -LiteralPath $old -Force -ErrorAction SilentlyContinue } catch { }
        }

        if (-not $onPath -and -not $NoModifyPath) {
            # The folder's lock keeps out installs into this folder alone;
            # this one, held for the edit alone, keeps out the rest.
            $pathLock = LockPath $target
            try {
                $key = $PathHive.CreateSubKey($PathKey)
                try {
                    $current = [string]$key.GetValue('Path', '', [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
                    # Read again under the locks: an install that ended
                    # while this one downloaded may have added this folder,
                    # and one into another folder may have added its own.
                    if (-not (OnPath $current $Dir)) {
                        $joined = if ($current) { $current.TrimEnd(';') + ';' + $Dir } else { $Dir }
                        $key.SetValue('Path', $joined, [Microsoft.Win32.RegistryValueKind]::ExpandString)
                    }
                } finally { $key.Close() }
            } finally {
                $pathLock.ReleaseMutex()
                $pathLock.Dispose()
            }
            try { Broadcast } catch { Note 'sign out and back in to pick up the new PATH' }
        } elseif (-not $onPath) {
            # Not [Environment]::SetEnvironmentVariable, which writes PATH
            # back expanded and as REG_SZ.
            Note "add $Dir to the machine PATH to run morzer by name: System Properties, Environment Variables, Path under System variables"
        }
    } finally {
        if ($lock) { $lock.Dispose() }
        Remove-Item -LiteralPath $work -Recurse -Force -ErrorAction SilentlyContinue
    }

    Report ''
    Report "morzer $Version installed"
    Report "  path      $target"
    Report "  sha256    $actual"
    Report "  PATH      $pathPlan"
    if (-not $onPath -and -not $NoModifyPath) { Note 'open a new terminal to pick up the new PATH' }
    Note 'next: `morzer doctor` checks what this machine needs to run a deployment'
}

try {
    Main
} catch {
    [Console]::Error.WriteLine("error: $($_.Exception.Message)")
    # Run as a file, the exit code says it failed. Run as a script block
    # in an operator's session, exit would close that session.
    if ($PSCommandPath) { exit 1 }
    $global:LASTEXITCODE = 1
}
