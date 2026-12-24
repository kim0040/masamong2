# Install or update Masamong for the current Windows user.
#   powershell -ExecutionPolicy Bypass -File install.ps1
#   powershell -ExecutionPolicy Bypass -File install.ps1 -Prefix C:\Apps\Masamong
#   powershell -ExecutionPolicy Bypass -File install.ps1 -Uninstall
#   powershell -ExecutionPolicy Bypass -File install.ps1 -Uninstall -RemoveKeys
#   irm https://raw.githubusercontent.com/kim0040/masamong2/main/install.ps1 | iex
# An install folder with other files in it is refused; -Force, or $env:MASAMONG_FORCE = '1' for the piped line, uses it.
# The first installation opens the setup page in the browser; -NoOpen, or $env:MASAMONG_NO_BROWSER = '1', leaves that out.
# -RemoveKeys also deletes the API keys Masamong saved in Windows Credential Manager (masamong/...).
param(
  [switch]$Uninstall,
  [switch]$RemoveKeys,
  [switch]$Force,
  [switch]$NoOpen,
  [string]$Prefix
)

# Where the owner of the computer allows only approved scripts, this one would stop somewhere in the middle.
if ("$($ExecutionContext.SessionState.LanguageMode)" -ne 'FullLanguage') {
  throw 'PowerShell runs only approved scripts on this computer, so Masamong cannot be installed on it: ask the person who manages the computer.'
}

$ErrorActionPreference = 'Stop'
$repo = 'kim0040/masamong2'
$script:ManifestName = '.masamong-manifest.json'
$script:WriteTestName = '.masamong-write-test' # there for a moment, to see whether the folder can be written
$script:ProgramNames = @('masamong.exe', 'masamongd.exe')
$script:NoticeNames = @('LICENSE', 'THIRD_PARTY_NOTICES.md', 'THIRD_PARTY_LICENSES.txt') # names that other software uses, too
$script:KnownInstallFiles = @($script:ProgramNames) + @($script:NoticeNames) + @('masamong.ico')
# Windows PowerShell 5.1 offers TLS 1.0/1.1 by default; GitHub needs 1.2.
try { [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12 } catch { }
# Where the user PATH lives; tests point it at a scratch key.
$script:UserEnvironmentKey = 'Environment'
if ($env:MASAMONG_INSTALL_ENV_KEY) { $script:UserEnvironmentKey = $env:MASAMONG_INSTALL_ENV_KEY }
$script:LoginKey = 'Software\Microsoft\Windows\CurrentVersion\Run' # what starts at login

function Normalize-PathEntry([string]$Value) {
  if ([string]::IsNullOrWhiteSpace($Value)) { return '' }
  $expanded = [Environment]::ExpandEnvironmentVariables($Value.Trim())
  try { $full = [IO.Path]::GetFullPath($expanded) } catch { $full = $expanded }
  $root = [IO.Path]::GetPathRoot($full)
  if ($full.Length -gt $root.Length) { $full = $full.TrimEnd([char[]]@('\', '/')) }
  return $full
}

function Assert-SafePrefix([string]$Path) {
  $full = Normalize-PathEntry $Path
  if ([string]::IsNullOrWhiteSpace($full)) { throw 'Install prefix is empty.' }
  $broad = New-Object 'System.Collections.Generic.List[string]'
  $root = [IO.Path]::GetPathRoot($full)
  if ($root) { $broad.Add((Normalize-PathEntry $root)) }
  foreach ($candidate in @(
    [Environment]::GetFolderPath('UserProfile'),
    $env:USERPROFILE,
    $env:ProgramFiles,
    [Environment]::GetEnvironmentVariable('ProgramFiles(x86)'),
    $env:ProgramW6432,
    $env:SystemRoot,
    $env:WINDIR
  )) {
    if (-not [string]::IsNullOrWhiteSpace($candidate)) { $broad.Add((Normalize-PathEntry $candidate)) }
  }
  foreach ($path in $broad) {
    if ([string]::Equals($full, $path, [StringComparison]::OrdinalIgnoreCase)) {
      throw "Refusing broad install prefix '$full'. Choose a dedicated Masamong directory."
    }
  }
  return $full
}

function Read-InstallManifest([string]$Dir, [string]$Suffix = '') {
  $path = (Join-Path $Dir $script:ManifestName) + $Suffix
  if (-not (Test-Path -LiteralPath $path -PathType Leaf)) { return $null }
  try {
    $manifest = Get-Content -LiteralPath $path -Raw -ErrorAction Stop | ConvertFrom-Json -ErrorAction Stop
    if ($manifest.version -ne 1 -or $null -eq $manifest.files) { return $null }
    $files = New-Object 'System.Collections.Generic.List[string]'
    foreach ($name in @($manifest.files)) {
      $leaf = [string]$name
      if ($script:KnownInstallFiles -contains $leaf -and -not $files.Contains($leaf)) { $files.Add($leaf) }
    }
    if ($files.Count -eq 0) { return $null }
    return @($files)
  } catch { return $null }
}

function Get-ManagedFiles([string]$Dir) {
  $files = Read-InstallManifest $Dir
  # the manifest does not name yet what an interrupted update added
  if ($null -eq $files -or (Test-OnlyOwnFiles $Dir)) { $files = @($script:KnownInstallFiles) }
  $all = New-Object 'System.Collections.Generic.List[string]'
  foreach ($name in $files) { if (-not $all.Contains([string]$name)) { $all.Add([string]$name) } }
  $all.Add($script:ManifestName)
  $all.Add($script:WriteTestName)
  return @($all)
}

function Remove-ManagedFiles([string]$Dir) {
  if (-not (Test-Path -LiteralPath $Dir -PathType Container)) { return $true }
  foreach ($name in Get-ManagedFiles $Dir) {
    foreach ($suffix in @('', '.new', '.old')) { # the last two: what an interrupted installation left
      $path = (Join-Path $Dir $name) + $suffix
      if (Test-Path -LiteralPath $path -PathType Leaf) { Remove-Item -LiteralPath $path -Force -ErrorAction Stop }
    }
  }
  if (@(Get-ChildItem -LiteralPath $Dir -Force -ErrorAction Stop).Count -eq 0) {
    # A browser that `masamong open` started can still have the folder as its working folder. An empty folder that
    # stays is no reason to end a removal halfway.
    try { Remove-Item -LiteralPath $Dir -Force -ErrorAction Stop } catch { return $true }
  }
  return -not (Test-Path -LiteralPath $Dir -PathType Container)
}

# Whether everything in a folder has a name that this script gives, also in the middle of an installation. An
# installation that was cut off before it wrote its manifest leaves such a folder. A LICENSE alone says nothing: one name
# must be there that nobody else gives.
function Test-OnlyOwnFiles([string]$Dir) {
  $own = @($script:KnownInstallFiles) + $script:ManifestName + $script:WriteTestName
  $items = @(Get-ChildItem -LiteralPath $Dir -Force -ErrorAction Stop)
  $ours = $items.Count -eq 0
  foreach ($item in $items) {
    $name = $item.Name -replace '\.(?:new|old)$', ''
    if ($item.PSIsContainer -or $own -notcontains $name) { return $false }
    if ($script:NoticeNames -notcontains $name) { $ours = $true }
  }
  return $ours
}

# MASAMONG_FORCE=1 is -Force for the piped script, which takes no switches.
function Assert-InstallDirectory([string]$Dir, [switch]$AllowNonEmpty) {
  if ($AllowNonEmpty -or $env:MASAMONG_FORCE -eq '1' -or -not (Test-Path -LiteralPath $Dir -PathType Container)) { return }
  foreach ($suffix in @('', '.old')) { if ($null -ne (Read-InstallManifest $Dir $suffix)) { return } }
  if (Test-OnlyOwnFiles $Dir) { return }
  throw "The folder '$Dir' has files in it that are not from Masamong. Look at what is there. To install into it anyway, run install.ps1 with -Force, or type `$env:MASAMONG_FORCE = '1' and run the same line again."
}

function Has-PathEntry([string]$PathValue, [string]$Entry) {
  if ($null -eq $PathValue) { return $false }
  $want = Normalize-PathEntry $Entry
  foreach ($part in $PathValue.Split([char]';', [StringSplitOptions]::None)) {
    if (-not [string]::IsNullOrWhiteSpace($part) -and
        [string]::Equals((Normalize-PathEntry $part), $want, [StringComparison]::OrdinalIgnoreCase)) { return $true }
  }
  return $false
}

# The user PATH is read and written through the registry value itself. [Environment]::GetEnvironmentVariable
# expands %VARS% and SetEnvironmentVariable stores a plain REG_SZ, which would turn
# %USERPROFILE%\... entries into fixed paths and change the value type.
function Get-UserPath {
  $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey($script:UserEnvironmentKey, $false)
  if ($null -eq $key) { return [pscustomobject]@{ Value = $null; Kind = [Microsoft.Win32.RegistryValueKind]::ExpandString } }
  try {
    $value = $key.GetValue('Path', $null, [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
    $kind = [Microsoft.Win32.RegistryValueKind]::ExpandString
    if ($null -ne $value) { $kind = $key.GetValueKind('Path') }
    return [pscustomobject]@{ Value = $value; Kind = $kind }
  } finally { $key.Close() }
}

# An empty PATH is no value at all, as before the first entry.
function Set-UserPath([string]$Value, [Microsoft.Win32.RegistryValueKind]$Kind) {
  $key = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey($script:UserEnvironmentKey)
  try {
    if ($Value) { $key.SetValue('Path', $Value, $Kind) } else { $key.DeleteValue('Path', $false) }
  } finally { $key.Close() }
  if ($script:UserEnvironmentKey -eq 'Environment') { Send-EnvironmentChange }
}

# Tell running programs (Explorer, so new terminals) that the environment changed.
function Send-EnvironmentChange {
  try {
    if (-not ('Masamong.NativeMethods' -as [type])) {
      Add-Type -Namespace Masamong -Name NativeMethods -MemberDefinition @'
[System.Runtime.InteropServices.DllImport("user32.dll", SetLastError = true, CharSet = System.Runtime.InteropServices.CharSet.Auto)]
public static extern System.IntPtr SendMessageTimeout(System.IntPtr hWnd, uint Msg, System.UIntPtr wParam, string lParam, uint fuFlags, uint uTimeout, out System.UIntPtr lpdwResult);
'@
    }
    $result = [UIntPtr]::Zero
    $null = [Masamong.NativeMethods]::SendMessageTimeout([IntPtr]0xffff, 0x001A, [UIntPtr]::Zero, 'Environment', 2, 5000, [ref]$result)
  } catch {
    Write-Warning "Could not tell running programs about the PATH change; open a new terminal after signing out and in again if 'masamong' is not found. ($($_.Exception.Message))"
  }
}

function Add-UserPathEntry([string]$Entry) {
  $current = Get-UserPath
  if (-not (Has-PathEntry $current.Value $Entry)) {
    $newPath = if ([string]::IsNullOrEmpty($current.Value)) { $Entry } else { $current.Value.TrimEnd(';') + ';' + $Entry }
    Set-UserPath $newPath $current.Kind
    $after = Get-UserPath
    if (-not [string]::Equals($after.Value, $newPath, [StringComparison]::Ordinal)) { throw 'Could not update the current user PATH.' }
  }
  if (-not (Has-PathEntry $env:Path $Entry)) {
    $env:Path = if ([string]::IsNullOrEmpty($env:Path)) { $Entry } else { $env:Path + ';' + $Entry }
  }
}

function Remove-PathEntry([string]$PathValue, [string]$Entry) {
  if ($null -eq $PathValue) { return $null }
  $want = Normalize-PathEntry $Entry
  $kept = New-Object 'System.Collections.Generic.List[string]'
  foreach ($part in $PathValue.Split([char]';', [StringSplitOptions]::None)) {
    if ([string]::IsNullOrWhiteSpace($part) -or
        -not [string]::Equals((Normalize-PathEntry $part), $want, [StringComparison]::OrdinalIgnoreCase)) {
      $kept.Add($part)
    }
  }
  return [string]::Join(';', $kept)
}

function Remove-UserPathEntry([string]$Entry) {
  $current = Get-UserPath
  $newPath = Remove-PathEntry $current.Value $Entry
  if ($null -ne $current.Value -and -not [string]::Equals($current.Value, $newPath, [StringComparison]::Ordinal)) {
    Set-UserPath $newPath $current.Kind
  }
}

# A field of an object, or nothing when it has none of that name: a caller's Set-StrictMode reaches the piped script,
# and there a field that an older version does not answer would end it.
function Get-Field($Object, [string]$Name) {
  if ($null -eq $Object) { return }
  $field = $Object.PSObject.Properties[$Name]
  if ($null -ne $field) { return $field.Value }
}

# Runs a program and returns what it printed on standard output. Standard error is kept apart: under
# $ErrorActionPreference = 'Stop', Windows PowerShell 5.1 turns a single stderr line into a terminating
# error, and masamong logs progress there. masamong writes UTF-8, and PowerShell reads a program in the code page of
# the console: on a Korean Windows a folder with a Korean name would arrive broken, and its JSON with it.
function Invoke-Masamong([string]$Exe, [string[]]$Arguments) {
  $previous = $ErrorActionPreference
  $ErrorActionPreference = 'Continue'
  $encoding = $null
  try {
    $encoding = [Console]::OutputEncoding
    [Console]::OutputEncoding = New-Object System.Text.UTF8Encoding($false)
  } catch { $encoding = $null } # no console (ISE, a service): there is no code page to change
  try {
    $all = @(& $Exe @Arguments 2>&1)
    $exitCode = $LASTEXITCODE
  } finally {
    $ErrorActionPreference = $previous
    if ($null -ne $encoding) { try { [Console]::OutputEncoding = $encoding } catch { } }
  }
  $out = @($all | Where-Object { $_ -isnot [System.Management.Automation.ErrorRecord] })
  if ($exitCode -ne 0) {
    $text = ($all | ForEach-Object { "$_" }) -join ' '
    throw "'$Exe $($Arguments -join ' ')' failed with exit code $exitCode. $text"
  }
  return $out
}

# Asks a program for its version and returns what it printed. It is asked with a data folder that does not
# exist: an older release opens the default one for this question, and a program that is not installed yet
# must not migrate the live database.
function Invoke-VersionQuestion([string]$Exe, [string]$ScratchDir) {
  $question = if ((Split-Path -Leaf $Exe) -eq 'masamongd.exe') { @('--version') } else { @('--output', 'json', 'version') }
  $previous = $env:MASAMONG_DATA_ROOT
  $env:MASAMONG_DATA_ROOT = Join-Path $ScratchDir 'no-data'
  try { return Invoke-Masamong $Exe $question } finally { $env:MASAMONG_DATA_ROOT = $previous }
}

# Runs a new program once to prove that it starts on this computer: an antivirus often stops only one of the two.
function Assert-ProgramRuns([string]$Exe, [string]$ScratchDir) {
  $name = Split-Path -Leaf $Exe
  try { $null = Invoke-VersionQuestion $Exe $ScratchDir }
  catch {
    # A masamongd that does not know the question says so and ends by itself: it started. A program that Windows ends
    # has a negative code.
    if ($name -eq 'masamongd.exe' -and $_.Exception.Message -match 'failed with exit code \d') { return }
    throw "Windows or your antivirus did not let $name start, so nothing was installed. What helps: https://github.com/$repo/wiki/Troubleshooting#windows-blocks-masamong`n$($_.Exception.Message)"
  }
}

# Takes the mark of a downloaded file off the programs: Windows asks about, or stops, a program that has it.
function Unblock-Programs([string]$Dir) {
  foreach ($name in $script:ProgramNames) {
    try { Unblock-File -LiteralPath (Join-Path $Dir $name) -ErrorAction SilentlyContinue } catch { }
  }
}

# The version that a program names, or nothing when it does not start.
function Get-ProgramVersion([string]$Exe, [string]$ScratchDir) {
  try { return [string]((Invoke-VersionQuestion $Exe $ScratchDir | Out-String).Trim() | ConvertFrom-Json -ErrorAction Stop).output.version }
  catch { return '' }
}

# Whether the two installed programs are a whole pair: both are there and start, and they are of one version.
function Test-InstalledPair([string]$Dir, [string]$ScratchDir) {
  $versions = @(foreach ($name in $script:ProgramNames) {
    $exe = Join-Path $Dir $name
    if (Test-Path -LiteralPath $exe -PathType Leaf) { Get-ProgramVersion $exe $ScratchDir } else { '' }
  })
  return [bool]($versions[0] -and $versions[0] -eq $versions[1])
}

function Get-InstalledProcesses([string]$CliPath, [string]$DaemonPath) {
  $cliFull = Normalize-PathEntry $CliPath
  $daemonFull = Normalize-PathEntry $DaemonPath
  Get-CimInstance -ClassName Win32_Process -ErrorAction Stop | Where-Object {
    $exe = Normalize-PathEntry ([string]$_.ExecutablePath)
    ($exe -and [string]::Equals($exe, $daemonFull, [StringComparison]::OrdinalIgnoreCase)) -or
    ($exe -and [string]::Equals($exe, $cliFull, [StringComparison]::OrdinalIgnoreCase) -and
      ([string]$_.CommandLine) -match '(?i)(?:^|[\s"])tray(?:["\s]|$)')
  }
}

# The data folder named on the command line of a daemon or tray, or nothing. A command that runs at login has
# every argument in quotes.
function Get-ProcessRoot($Process) {
  $m = [regex]::Match([string]$Process.CommandLine, '--data-root"?(?:=|\s+)(?:"([^"]+)"|(\S+))')
  if (-not $m.Success) { return '' }
  if ($m.Groups[1].Success) { return (Normalize-PathEntry $m.Groups[1].Value) }
  return (Normalize-PathEntry $m.Groups[2].Value)
}

# The data folder that a process of this installation runs the service for: the default one when its command line
# names none, and nothing for a tray, or for the supervisor, whose work is to start the service again when it ends.
function Get-ServedRoot($Process, [string]$DaemonPath) {
  if (-not [string]::Equals((Normalize-PathEntry ([string]$Process.ExecutablePath)), (Normalize-PathEntry $DaemonPath), [StringComparison]::OrdinalIgnoreCase)) { return '' }
  if (([string]$Process.CommandLine) -match '(?:^|[\s"])--?supervise(?:["\s]|$)') { return '' }
  $root = Get-ProcessRoot $Process
  if ($root) { return $root }
  return [string](Get-InstanceRoots @() | Select-Object -First 1)
}

# The data folders of every instance that is (or may be) running: the default one, plus each folder named
# by --data-root on the command line of a running daemon or tray.
function Get-InstanceRoots($Processes) {
  $roots = New-Object 'System.Collections.Generic.List[string]'
  $default = $env:MASAMONG_DATA_ROOT
  if ([string]::IsNullOrWhiteSpace($default) -and -not [string]::IsNullOrWhiteSpace($env:APPDATA)) { $default = Join-Path $env:APPDATA 'Masamong' }
  if (-not [string]::IsNullOrWhiteSpace($default)) { $roots.Add((Normalize-PathEntry $default)) }
  foreach ($process in $Processes) {
    $full = Get-ProcessRoot $process
    if ($full -and -not ($roots | Where-Object { [string]::Equals($_, $full, [StringComparison]::OrdinalIgnoreCase) })) { $roots.Add($full) }
  }
  return @($roots)
}

# Whether a program is one of another installation of Masamong. The programs use the real name of a folder behind a
# symbolic link, so one that was created at the same moment as ours is ours.
function Test-OtherInstall([string]$Program, [string]$InstallDir) {
  if ([string]::IsNullOrWhiteSpace($Program)) { return $false }
  try {
    $own = Join-Path $InstallDir ([IO.Path]::GetFileName($Program))
    if ([string]::Equals((Normalize-PathEntry $Program), (Normalize-PathEntry $own), [StringComparison]::OrdinalIgnoreCase)) { return $false }
    return (Get-Item -LiteralPath $Program -Force -ErrorAction Stop).CreationTimeUtc -ne (Get-Item -LiteralPath $own -Force -ErrorAction Stop).CreationTimeUtc
  } catch { return $true } # one of the two is gone
}

# The folder of the running service with this process ID when it belongs to another installation, or nothing.
function Get-OtherServiceFolder($ProcessId, [string]$InstallDir) {
  if (-not $ProcessId) { return '' }
  foreach ($process in @(Get-CimInstance -ClassName Win32_Process -ErrorAction Stop | Where-Object { $_.ProcessId -eq $ProcessId })) {
    if (Test-OtherInstall $process.ExecutablePath $InstallDir) { return [IO.Path]::GetDirectoryName($process.ExecutablePath) }
  }
  return ''
}

# Whether the entry that starts the icon at login for this data folder belongs to another installation.
function Test-OtherLoginEntry([string]$Root, [string]$InstallDir) {
  $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey($script:LoginKey, $false)
  if ($null -eq $key) { return $false }
  try {
    foreach ($name in @($key.GetValueNames() | Where-Object { $_ -like 'Masamong-*' })) {
      $entry = [pscustomobject]@{ CommandLine = [string]$key.GetValue($name) }
      if ($entry.CommandLine -notmatch '^\s*"([^"]+)"' -or -not (Test-OtherInstall $Matches[1] $InstallDir)) { continue }
      if ([string]::Equals((Get-ProcessRoot $entry), (Normalize-PathEntry $Root), [StringComparison]::OrdinalIgnoreCase)) { return $true }
    }
  } finally { $key.Close() }
  return $false
}

# The status of an instance once it runs or is stopped. A service that is still starting (a migration, an
# unfinished restore) cannot take a stop request, and ending it by force would cut that work off, so it is
# waited for. A version that does not report this state calls such a service "not running", and one without its
# console too: there a running service process of this data folder counts as starting.
function Get-SettledStatus([string]$Cli, [string]$Root, [int]$WaitSeconds = 600) {
  $daemon = Join-Path (Split-Path -Parent $Cli) 'masamongd.exe'
  $folder = Normalize-PathEntry $Root
  $deadline = [DateTime]::UtcNow.AddSeconds($WaitSeconds)
  $told = $false
  while ($true) {
    $statusText = (Invoke-Masamong $Cli @('--output', 'json', '--data-root', $Root, 'status') | Out-String).Trim()
    $status = $statusText | ConvertFrom-Json -ErrorAction Stop
    $starting = Get-Field $status.output 'starting'
    $hint = ''
    if (($null -eq $starting) -and ($status.output.running -ne $true)) {
      $starting = @(Get-InstalledProcesses $Cli $daemon | Where-Object { [string]::Equals((Get-ServedRoot $_ $daemon), $folder, [StringComparison]::OrdinalIgnoreCase) }).Count -gt 0
      $hint = ' If it runs with its console turned off, stop it where it was started (its service manager, or Ctrl+C in its terminal).'
    }
    if (-not $starting) { return $status }
    if ([DateTime]::UtcNow -ge $deadline) { throw "Masamong is still starting for data root '$Root'. Wait until it is up, then run this again.$hint" }
    if (-not $told) {
      Write-Host "Masamong is still starting for data root '$Root'. Waiting until it is up...$hint"
      $told = $true
    }
    Start-Sleep -Milliseconds 500
  }
}

# Stops every Masamong instance that runs from InstallDir; one of another installation, and what starts that one at login,
# is left alone, also when both use the same data folder. RunningRoots is filled from a complete status
# snapshot before the first stop, so a failure partway through still leaves an exact restart list. By force ends
# only what was asked to stop and does not within GraceSeconds, and what serves nothing: a tray, or a supervisor
# between two starts of a service that crashes.
function Stop-InstalledPrograms([string]$InstallDir, [System.Collections.Generic.List[string]]$RunningRoots, [switch]$RemoveAutostart, [int]$GraceSeconds = 20) {
  $cli = Join-Path $InstallDir 'masamong.exe'
  $daemon = Join-Path $InstallDir 'masamongd.exe'
  $cliExists = Test-Path -LiteralPath $cli -PathType Leaf

  $RunningRoots.Clear()
  $others = @()
  $patience = [DateTime]::UtcNow.AddSeconds(600)
  while ($true) {
    $roots = @()
    if ($cliExists) { $roots = Get-InstanceRoots @(Get-InstalledProcesses $cli $daemon) }
    $asked = New-Object 'System.Collections.Generic.List[string]'
    foreach ($root in $roots) {
      if (-not (Test-Path -LiteralPath $root -PathType Container)) { continue }
      $status = Get-SettledStatus $cli $root
      if ($status.output.running -ne $true) { continue }
      $other = Get-OtherServiceFolder (Get-Field $status.output 'pid') $InstallDir
      if ($other) {
        if ($others -notcontains $other) { Write-Host "The bot goes on running from $other." }
        $others += $other
        continue
      }
      if ((Get-Field $status.output 'console') -eq $false) {
        # it takes no stop request, and Windows does not let go of the program file of a running service
        throw "Masamong runs with its console turned off for data root '$root', so this script cannot stop it. Stop it where it was started (its service manager, or Ctrl+C in its terminal), then run this again."
      }
      $asked.Add($root)
      if (-not $RunningRoots.Contains($root)) { $RunningRoots.Add($root) }
    }

    if ($asked.Count -gt 0) { Write-Host 'Stopping the running bot. This can take up to a minute.' }
    foreach ($root in $roots) {
      if (-not (Test-Path -LiteralPath $root -PathType Container)) { continue }
      if ($RemoveAutostart -and -not (Test-OtherLoginEntry $root $InstallDir)) { $null = Invoke-Masamong $cli @('--output', 'json', '--data-root', $root, 'autostart', 'off') }
      if ($asked.Contains($root)) { $null = Invoke-Masamong $cli @('--output', 'json', '--data-root', $root, 'stop') }
    }

    # `stop` also closes the tray; wait for a clean exit before ending anything.
    $graceful = [DateTime]::UtcNow.AddSeconds($GraceSeconds)
    do {
      $remaining = @(Get-InstalledProcesses $cli $daemon)
      if ($remaining.Count -eq 0) { return }
      Start-Sleep -Milliseconds 250
    } while ([DateTime]::UtcNow -lt $graceful)

    # A service that was not asked started since then: it is waited for and asked like the others. Without
    # masamong.exe none can be asked: there the record that a service writes once it is up tells.
    $late = ''
    foreach ($process in $remaining) {
      $root = Get-ServedRoot $process $daemon
      if (-not $root -or -not (Test-Path -LiteralPath $root -PathType Container)) { continue }
      if ($asked | Where-Object { [string]::Equals($_, $root, [StringComparison]::OrdinalIgnoreCase) }) { continue }
      if ($cliExists -or -not (Test-Path -LiteralPath (Join-Path $root 'daemon.json') -PathType Leaf)) { $late = $root }
    }
    if (-not $late) { break }
    if (-not $cliExists -or [DateTime]::UtcNow -ge $patience) { throw "Masamong is still starting for data root '$late'. Wait until it is up, then run this again." }
  }
  foreach ($process in $remaining) {
    if ([int]$process.ProcessId -eq $PID) { continue }
    Write-Warning "Process $($process.ProcessId) did not exit after 'masamong stop'; ending it."
    Stop-Process -Id ([int]$process.ProcessId) -Force -ErrorAction SilentlyContinue
  }
  $deadline = [DateTime]::UtcNow.AddSeconds(25)
  do {
    $remaining = @(Get-InstalledProcesses $cli $daemon)
    if ($remaining.Count -eq 0) { return }
    Start-Sleep -Milliseconds 250
  } while ([DateTime]::UtcNow -lt $deadline)
  $ids = ($remaining | ForEach-Object { $_.ProcessId }) -join ', '
  throw "Masamong tray or daemon processes did not exit (process IDs: $ids). Close them and retry."
}

function Assert-Copy([string]$Source, [string]$Destination) {
  Copy-Item -LiteralPath $Source -Destination $Destination -Force -ErrorAction Stop
  if (-not (Test-Path -LiteralPath $Destination -PathType Leaf)) { throw "Copy did not create $Destination" }
  # On the disk before it takes the place of another file: a power cut right after that would leave an empty program.
  try {
    $stream = [IO.File]::Open($Destination, [IO.FileMode]::Open, [IO.FileAccess]::ReadWrite, [IO.FileShare]::Read)
    try { $stream.Flush($true) } finally { $stream.Close() }
  } catch { }
  $sourceHash = (Get-FileHash -LiteralPath $Source -Algorithm SHA256).Hash
  $destHash = (Get-FileHash -LiteralPath $Destination -Algorithm SHA256).Hash
  if ($sourceHash -ne $destHash) { throw "Copied file did not verify: $Destination" }
}

# Proves the install folder can be written (creating it when it is missing) before anything is stopped.
function Assert-Writable([string]$Dir) {
  $probe = Join-Path $Dir $script:WriteTestName
  try {
    New-Item -ItemType Directory -Force -Path $Dir -ErrorAction Stop | Out-Null
    Set-Content -LiteralPath $probe -Value 'x' -ErrorAction Stop
    Remove-Item -LiteralPath $probe -Force -ErrorAction Stop
  } catch {
    throw "Cannot write to $Dir ($($_.Exception.Message)). Nothing was stopped or changed. Run PowerShell as administrator for this folder, or choose another one with -Prefix <folder>."
  }
}

# Replaces the installed programs with the staged ones. The old files are renamed aside first and put
# back if anything fails, so a failed update leaves the previous version in place.
function Install-Staged([string]$Dir, [string[]]$Names, [string]$StageSuffix, [switch]$KeepBackup) {
  $moved = New-Object 'System.Collections.Generic.List[string]'
  $hadOriginal = @{}
  try {
    foreach ($name in $Names) {
      $target = Join-Path $Dir $name
      if (Test-Path -LiteralPath $target -PathType Leaf) {
        $hadOriginal[$name] = $true
        Move-Item -LiteralPath $target -Destination ($target + '.old') -Force -ErrorAction Stop
        $moved.Add($name)
      }
      Move-Item -LiteralPath ($target + $StageSuffix) -Destination $target -Force -ErrorAction Stop
    }
  } catch {
    foreach ($name in $Names) {
      $target = Join-Path $Dir $name
      if ($hadOriginal.ContainsKey($name) -and (Test-Path -LiteralPath ($target + '.old') -PathType Leaf)) {
        Remove-Item -LiteralPath $target -Force -ErrorAction SilentlyContinue
        Move-Item -LiteralPath ($target + '.old') -Destination $target -Force -ErrorAction SilentlyContinue
      } elseif (-not $hadOriginal.ContainsKey($name)) {
        Remove-Item -LiteralPath $target -Force -ErrorAction SilentlyContinue
      }
      Remove-Item -LiteralPath ($target + $StageSuffix) -Force -ErrorAction SilentlyContinue
    }
    throw
  }
  if (-not $KeepBackup) {
    foreach ($name in $moved) { Remove-Item -LiteralPath ((Join-Path $Dir $name) + '.old') -Force -ErrorAction SilentlyContinue }
  }
}

function Restore-Staged([string]$Dir, [string[]]$Names, [string]$StageSuffix, [string[]]$PreviouslyPresent) {
  $had = @{}
  foreach ($name in $PreviouslyPresent) { $had[$name] = $true }
  foreach ($name in $Names) {
    $target = Join-Path $Dir $name
    $backup = $target + '.old'
    if ($had.ContainsKey($name)) {
      if (Test-Path -LiteralPath $backup -PathType Leaf) {
        Remove-Item -LiteralPath $target -Force -ErrorAction Stop
        Move-Item -LiteralPath $backup -Destination $target -Force -ErrorAction Stop
      } elseif (-not (Test-Path -LiteralPath $target -PathType Leaf)) {
        throw "The original install file could not be restored: $target"
      }
    } else {
      Remove-Item -LiteralPath $target -Force -ErrorAction SilentlyContinue
    }
    Remove-Item -LiteralPath ($target + $StageSuffix) -Force -ErrorAction SilentlyContinue
  }
}

function Complete-Staged([string]$Dir, [string[]]$Names, [string]$StageSuffix) {
  foreach ($name in $Names) {
    Remove-Item -LiteralPath ((Join-Path $Dir $name) + '.old') -Force -ErrorAction SilentlyContinue
    Remove-Item -LiteralPath ((Join-Path $Dir $name) + $StageSuffix) -Force -ErrorAction SilentlyContinue
  }
}

function Write-InstallManifest([string]$Dir, [string[]]$Files) {
  $path = Join-Path $Dir $script:ManifestName
  $backup = $path + '.old'
  $temp = $path + '.new'
  if (Test-Path -LiteralPath $backup) { throw "An unfinished manifest recovery file exists: $backup" }
  $safeFiles = New-Object 'System.Collections.Generic.List[string]'
  foreach ($name in $Files) {
    if ($script:KnownInstallFiles -contains [string]$name -and -not $safeFiles.Contains([string]$name)) { $safeFiles.Add([string]$name) }
  }
  if (Test-Path -LiteralPath $path -PathType Leaf) { Move-Item -LiteralPath $path -Destination $backup -Force -ErrorAction Stop }
  try {
    $json = @{ version = 1; files = @($safeFiles) } | ConvertTo-Json -Depth 4 -Compress
    [IO.File]::WriteAllText($temp, $json + "`n", (New-Object System.Text.UTF8Encoding($false)))
    Move-Item -LiteralPath $temp -Destination $path -Force -ErrorAction Stop
  } catch {
    Remove-Item -LiteralPath $temp -Force -ErrorAction SilentlyContinue
    if (Test-Path -LiteralPath $backup -PathType Leaf) {
      Remove-Item -LiteralPath $path -Force -ErrorAction SilentlyContinue
      Move-Item -LiteralPath $backup -Destination $path -Force -ErrorAction SilentlyContinue
    }
    throw
  }
}

function Restore-InstallManifest([string]$Dir, [bool]$PreviouslyPresent) {
  $path = Join-Path $Dir $script:ManifestName
  $backup = $path + '.old'
  Remove-Item -LiteralPath ($path + '.new') -Force -ErrorAction SilentlyContinue
  if ($PreviouslyPresent) {
    if (Test-Path -LiteralPath $backup -PathType Leaf) {
      Remove-Item -LiteralPath $path -Force -ErrorAction SilentlyContinue
      Move-Item -LiteralPath $backup -Destination $path -Force -ErrorAction Stop
    } elseif (-not (Test-Path -LiteralPath $path -PathType Leaf)) {
      throw "The original install manifest could not be restored: $path"
    }
  } else {
    Remove-Item -LiteralPath $path -Force -ErrorAction SilentlyContinue
  }
}

function Complete-InstallManifest([string]$Dir) {
  $path = Join-Path $Dir $script:ManifestName
  Remove-Item -LiteralPath ($path + '.old') -Force -ErrorAction SilentlyContinue
  Remove-Item -LiteralPath ($path + '.new') -Force -ErrorAction SilentlyContinue
}

function Start-HealthyInstances([string]$Cli, [string[]]$Roots) {
  foreach ($root in $Roots) {
    $null = Invoke-Masamong $Cli @('--output', 'json', '--data-root', $root, 'start')
    $deadline = [DateTime]::UtcNow.AddSeconds(20)
    $healthy = $false
    $last = ''
    do {
      try {
        $statusText = (Invoke-Masamong $Cli @('--output', 'json', '--data-root', $root, 'status') | Out-String).Trim()
        $status = $statusText | ConvertFrom-Json -ErrorAction Stop
        if ($status.output.running -eq $true) { $healthy = $true; break }
        $last = 'the daemon did not report running'
      } catch { $last = $_.Exception.Message }
      Start-Sleep -Milliseconds 250
    } while ([DateTime]::UtcNow -lt $deadline)
    if (-not $healthy) { throw "Masamong did not become healthy for data root '$root': $last" }
  }
}

function Assert-NoInstallRecoveryFiles([string]$Dir, [string[]]$Names, [switch]$Staged) {
  foreach ($name in $Names) {
    $suffixes = if ($Staged) { @('.old') } else { @('.old', '.new') }
    foreach ($suffix in $suffixes) {
      $path = (Join-Path $Dir $name) + $suffix
      if (Test-Path -LiteralPath $path) { throw "An unfinished install recovery file exists: $path" }
    }
  }
  $manifest = Join-Path $Dir $script:ManifestName
  foreach ($suffix in @('.old', '.new')) {
    if (Test-Path -LiteralPath ($manifest + $suffix)) { throw "An unfinished install recovery file exists: $($manifest + $suffix)" }
  }
}

# Clears what an installation left that was cut off by a closed window or a power cut, where nothing could undo it.
# The staged files (.new) are only copies. The files set aside (.old) go back over the programs when these are no whole
# pair: the swap, or its undoing, stopped halfway. Else the new pair was complete, and they are deleted.
# Returns whether there was anything to clear.
function Repair-InterruptedInstall([string]$Dir, [string[]]$Names, [string]$ScratchDir) {
  $found = $false
  $file = ''
  try {
    foreach ($name in @($Names) + $script:ManifestName) {
      $file = (Join-Path $Dir $name) + '.new'
      if (-not (Test-Path -LiteralPath $file -PathType Leaf)) { continue }
      $found = $true
      Remove-Item -LiteralPath $file -Force -ErrorAction Stop
    }
    $restore = $false
    if (@($script:ProgramNames | Where-Object { Test-Path -LiteralPath ((Join-Path $Dir $_) + '.old') -PathType Leaf }).Count -gt 0) {
      $restore = -not (Test-InstalledPair $Dir $ScratchDir)
    }
    foreach ($name in @($Names) + $script:ManifestName) {
      $path = Join-Path $Dir $name
      $backup = $path + '.old'
      if (-not (Test-Path -LiteralPath $backup -PathType Leaf)) { continue }
      $found = $true
      $file = $backup
      $back = -not (Test-Path -LiteralPath $path -PathType Leaf)
      if ($script:ProgramNames -contains $name) { $back = $back -or $restore }
      if ($name -eq $script:ManifestName) { $back = $null -eq (Read-InstallManifest $Dir) }
      if (-not $back) { Remove-Item -LiteralPath $backup -Force -ErrorAction Stop; continue }
      if (Test-Path -LiteralPath $path -PathType Leaf) {
        $file = $path
        Remove-Item -LiteralPath $path -Force -ErrorAction Stop
        $file = $backup
      }
      Move-Item -LiteralPath $backup -Destination $path -Force -ErrorAction Stop
    }
  } catch {
    throw "An earlier installation was interrupted, and the file $file is still in use. Close Masamong (icon next to the clock, Stop Masamong) or restart the computer, then run the same line again. ($($_.Exception.Message))"
  }
  return $found
}

# One recovery boundary covers the stop, file swap, PATH update, and health checks. The caller stages
# and verifies every input before entering this function, so all recoverable work starts only after that.
function Invoke-InstallTransaction([string]$Dir, [string[]]$Names, [string]$StageSuffix, [string[]]$ManagedFiles,
    [System.Collections.Generic.List[string]]$RunningRoots, $UserPathBefore, [string]$ProcessPathBefore,
    [bool]$ManifestPreviouslyPresent, [string[]]$OldManagedFiles) {
  Assert-NoInstallRecoveryFiles $Dir $Names -Staged
  $previouslyPresent = @($Names | Where-Object { Test-Path -LiteralPath (Join-Path $Dir $_) -PathType Leaf })
  $staged = $false
  $manifestWritten = $false
  $pathAttempted = $false
  $startAttempted = $false
  $cli = Join-Path $Dir 'masamong.exe'
  try {
    Stop-InstalledPrograms $Dir $RunningRoots
    Install-Staged $Dir $Names $StageSuffix -KeepBackup
    $staged = $true
    $files = New-Object 'System.Collections.Generic.List[string]'
    foreach ($name in @($OldManagedFiles) + @($ManagedFiles)) {
      if ($script:KnownInstallFiles -contains [string]$name -and -not $files.Contains([string]$name)) { $files.Add([string]$name) }
    }
    Write-InstallManifest $Dir @($files)
    $manifestWritten = $true
    $pathAttempted = $true
    Add-UserPathEntry $Dir
    if (-not (Has-PathEntry (Get-UserPath).Value $Dir) -or -not (Has-PathEntry $env:Path $Dir)) {
      throw "PATH verification failed for $Dir."
    }
    if ($RunningRoots.Count -gt 0) {
      $startAttempted = $true
      Start-HealthyInstances $cli @($RunningRoots)
    }
    Complete-Staged $Dir $Names $StageSuffix
    Complete-InstallManifest $Dir
  } catch {
    $failure = $_
    $recoveryErrors = New-Object 'System.Collections.Generic.List[string]'
    if ($startAttempted) {
      try {
        $newRoots = New-Object 'System.Collections.Generic.List[string]'
        Stop-InstalledPrograms $Dir $newRoots
      } catch { $recoveryErrors.Add("stopping the new service: $($_.Exception.Message)") }
    }
    if ($staged) {
      try { Restore-Staged $Dir $Names $StageSuffix $previouslyPresent }
      catch { $recoveryErrors.Add("restoring the previous executables: $($_.Exception.Message)") }
    }
    if ($manifestWritten -or (Test-Path -LiteralPath ((Join-Path $Dir $script:ManifestName) + '.old'))) {
      try { Restore-InstallManifest $Dir $ManifestPreviouslyPresent }
      catch { $recoveryErrors.Add("restoring the previous manifest: $($_.Exception.Message)") }
    }
    if ($pathAttempted) {
      # only our own entry: another program can have added one of its own meanwhile
      try {
        if (-not (Has-PathEntry $UserPathBefore.Value $Dir)) { Remove-UserPathEntry $Dir }
        $env:Path = $ProcessPathBefore
      }
      catch { $recoveryErrors.Add("restoring the user PATH: $($_.Exception.Message)") }
    }
    if ($RunningRoots.Count -gt 0) {
      try { Start-HealthyInstances $cli @($RunningRoots) }
      catch { $recoveryErrors.Add("restarting the previous data roots: $($_.Exception.Message)") }
    }
    if ($recoveryErrors.Count -gt 0) {
      throw [InvalidOperationException]::new("Install failed: $($failure.Exception.Message) Recovery also failed: $($recoveryErrors -join '; ')", $failure.Exception)
    }
    throw $failure
  }
}

function Get-GoVersion([string]$VersionText) {
  $value = $VersionText -replace '^go', ''
  if ($value -notmatch '^\d+\.\d+(?:\.\d+)?') { throw "Could not read Go version '$VersionText'." }
  return [version]$Matches[0]
}

# The tag of the newest release, from the redirect of github.com/<repo>/releases/latest (no API quota).
function Resolve-LatestTag {
  try {
    $request = [Net.HttpWebRequest]::Create("https://github.com/$repo/releases/latest")
    $request.AllowAutoRedirect = $false
    $request.UserAgent = 'Masamong-Installer'
    $response = $request.GetResponse()
    try {
      $location = [string]$response.Headers['Location']
    } finally { $response.Close() }
    if ($location -match '/releases/tag/([^/?#]+)$') { return [Uri]::UnescapeDataString($Matches[1]) }
  } catch { }
  try {
    $release = Invoke-RestMethod -Uri "https://api.github.com/repos/$repo/releases/latest" -Headers @{ 'User-Agent' = 'Masamong-Installer' }
    return [string]$release.tag_name
  } catch { }
  return ''
}

function Get-ReleaseBinaries([string]$OutputDir) {
  $ProgressPreference = 'SilentlyContinue' # in here only: drawing the bar makes Windows PowerShell 5.1 download many times slower
  $archName = $env:PROCESSOR_ARCHITEW6432
  if ([string]::IsNullOrWhiteSpace($archName)) { $archName = $env:PROCESSOR_ARCHITECTURE }
  switch -Regex ($archName) {
    '^(ARM64)$' { $arch = 'arm64'; break }
    '^(AMD64|x64)$' { $arch = 'amd64'; break }
    default { throw "Unsupported Windows architecture '$archName' (supported: amd64, arm64)." }
  }
  $archiveName = "masamong_windows_$arch.zip"
  $requested = $env:MASAMONG_VERSION
  if ([string]::IsNullOrWhiteSpace($requested) -or $requested -eq 'latest') {
    $tag = Resolve-LatestTag
    if ([string]::IsNullOrWhiteSpace($tag)) { throw 'Could not find the latest Masamong release on GitHub. Check the network, or set MASAMONG_VERSION to a release tag.' }
  } else {
    $tag = $requested
  }
  # every file comes from the one tag resolved here, so the archive and its checksums cannot be from
  # two different releases
  $base = "https://github.com/$repo/releases/download/$([Uri]::EscapeDataString($tag))"

  Write-Host 'Downloading Masamong. This can take a minute or two.'
  $zipPath = Join-Path $OutputDir $archiveName
  $sumsPath = Join-Path $OutputDir 'SHA256SUMS'
  Invoke-WebRequest -UseBasicParsing -Uri "$base/$archiveName" -OutFile $zipPath -Headers @{ 'User-Agent' = 'Masamong-Installer' }
  Invoke-WebRequest -UseBasicParsing -Uri "$base/SHA256SUMS" -OutFile $sumsPath -Headers @{ 'User-Agent' = 'Masamong-Installer' }
  Write-Host 'Checking the download.'
  $sumLine = Get-Content -LiteralPath $sumsPath | Where-Object { $_ -match ('^([0-9a-fA-F]{64})\s+\*?' + [regex]::Escape($archiveName) + '\s*$') } | Select-Object -First 1
  if (-not $sumLine) { throw "SHA256SUMS has no checksum for $archiveName." }
  $expectedHash = ([regex]::Match($sumLine, '^([0-9a-fA-F]{64})')).Groups[1].Value.ToUpperInvariant()
  $actualHash = (Get-FileHash -LiteralPath $zipPath -Algorithm SHA256).Hash.ToUpperInvariant()
  if ($actualHash -ne $expectedHash) { throw "Checksum verification failed for $archiveName." }

  $extract = Join-Path $OutputDir 'release'
  Expand-Archive -LiteralPath $zipPath -DestinationPath $extract -Force
  $releaseDir = Join-Path $extract "masamong_windows_$arch"
  foreach ($name in @('masamong.exe', 'masamongd.exe')) {
    if (-not (Test-Path -LiteralPath (Join-Path $releaseDir $name) -PathType Leaf)) {
      throw "The verified release archive is missing $name."
    }
    Assert-Copy (Join-Path $releaseDir $name) (Join-Path $OutputDir $name)
  }
  return $releaseDir
}

# Whether no installation is in the folder yet. A program that an interrupted update set aside counts as one.
function Test-FirstInstall([string]$Dir) {
  $cli = Join-Path $Dir 'masamong.exe'
  return -not ((Test-Path -LiteralPath $cli -PathType Leaf) -or (Test-Path -LiteralPath ($cli + '.old') -PathType Leaf))
}

function Test-OutputRedirected { try { return [Console]::IsOutputRedirected } catch { return $true } }

# The setup page opens by itself only for somebody who sits in front of this window.
function Test-OpenAfterInstall([bool]$First, [bool]$NoOpen, [bool]$Redirected) {
  return ($First -and -not $NoOpen -and -not $Redirected -and [string]::IsNullOrWhiteSpace($env:SSH_CONNECTION) -and [string]::IsNullOrWhiteSpace($env:MASAMONG_NO_BROWSER))
}

# The end of an installation: the setup page, or the command that opens it. The window of the piped script knows the
# new PATH already; the window that started a script file does not. MaybeOff: an interrupted update can have stopped
# the bot, and nothing on the disk tells whether it ran.
function Show-NextStep([string]$ExePath, [bool]$First, [bool]$NoOpen, [bool]$Piped, [bool]$MaybeOff = $false) {
  $command = "& '" + $ExePath.Replace("'", "''") + "' open"
  Write-Host ''
  if (Test-OpenAfterInstall $First $NoOpen (Test-OutputRedirected)) {
    Write-Host 'Masamong is installed. The setup page opens in your browser now. You can close this window: the bot keeps running.'
    $ErrorActionPreference = 'Continue' # in here only: a line on standard error is no failure
    $problem = ''
    Push-Location -LiteralPath (Split-Path -Parent $ExePath) # the service keeps its working folder in use: not the unpacked ZIP
    try {
      & $ExePath open
      if ($LASTEXITCODE -ne 0) { $problem = "exit code $LASTEXITCODE" }
    } catch { $problem = $_.Exception.Message } finally { Pop-Location }
    if ($problem) { Write-Warning "Masamong is installed, but the setup page did not open ($problem). To open it, run: $command" }
    return
  }
  if ($MaybeOff) { Write-Host 'The bot may be off, because the installation before this one was interrupted. To start it:' }
  else { Write-Host 'Next:' }
  if ($First -and $Piped) {
    Write-Host '  masamong open'
    return
  }
  if (Test-InStartMenu (Split-Path -Parent $ExePath)) { # the window of a double click takes no more commands: the next key closes it
    Write-Host '  Open Masamong from the Start menu.'
    Write-Host "  Or in PowerShell: $command"
    return
  }
  Write-Host "  In PowerShell: $command"
}

function Test-SamePath([string]$One, [string]$Other) {
  return [string]::Equals((Normalize-PathEntry $One), (Normalize-PathEntry $Other), [StringComparison]::OrdinalIgnoreCase)
}

function Get-StartMenuPath {
  if ([string]::IsNullOrWhiteSpace($env:APPDATA)) { throw 'APPDATA is not set' }
  return (Join-Path $env:APPDATA 'Microsoft\Windows\Start Menu\Programs\Masamong.lnk')
}

# Whether the entry in the Start menu starts the installation in this folder: an installation elsewhere can own it.
function Test-InStartMenu([string]$Dir) { try { return (Test-SamePath (Get-ShortcutFolder (Get-StartMenuPath)) $Dir) } catch { return $false } }

# The folder of the program that a shortcut starts, or nothing.
function Get-ShortcutFolder([string]$Path) {
  if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) { return '' }
  $target = [string](New-Object -ComObject WScript.Shell).CreateShortcut($Path).TargetPath
  if ([string]::IsNullOrWhiteSpace($target)) { return '' }
  return (Split-Path -Parent $target)
}

# One entry has the name: an installation in a folder of its own leaves the entry of another one alone.
function Test-ShortcutWanted([string]$CurrentFolder, [string]$Dir, [bool]$DefaultPrefix) {
  return ($DefaultPrefix -or -not $CurrentFolder -or (Test-SamePath $CurrentFolder $Dir))
}

function Add-StartMenuShortcut([string]$Dir, [bool]$DefaultPrefix) {
  try {
    $path = Get-StartMenuPath
    if (-not (Test-ShortcutWanted (Get-ShortcutFolder $path) $Dir $DefaultPrefix)) { return }
    New-Item -ItemType Directory -Force -Path (Split-Path -Parent $path) -ErrorAction Stop | Out-Null
    $exe = Join-Path $Dir 'masamong.exe'
    $icon = Join-Path $Dir 'masamong.ico'
    if (-not (Test-Path -LiteralPath $icon -PathType Leaf)) { $icon = $exe }
    $link = (New-Object -ComObject WScript.Shell).CreateShortcut($path)
    $link.TargetPath = $exe
    $link.Arguments = 'open'
    $link.WorkingDirectory = $Dir
    $link.WindowStyle = 7 # minimised: the browser is what the person looks at
    $link.IconLocation = "$icon,0"
    $link.Save()
    if (-not (Test-SamePath (Get-ShortcutFolder $path) $Dir)) { # a folder name that this Windows cannot write into a shortcut
      Remove-Item -LiteralPath $path -Force -ErrorAction SilentlyContinue
      throw "a shortcut to $exe cannot be written"
    }
    Write-Host 'Masamong is in your Start menu.'
  } catch {
    Write-Warning "Masamong could not be added to the Start menu; 'masamong open' in a new terminal does the same. ($($_.Exception.Message))"
  }
}

function Remove-StartMenuShortcut([string]$Dir) {
  try {
    $path = Get-StartMenuPath
    $folder = Get-ShortcutFolder $path
    if ($folder -and (Test-SamePath $folder $Dir)) { Remove-Item -LiteralPath $path -Force -ErrorAction Stop }
  } catch { Write-Warning "Masamong could not be taken out of the Start menu. ($($_.Exception.Message))" }
}

# Credential Manager entries Masamong wrote: target "masamong/<instance>/<key id>". cmdkey translates its words, so
# only what stands before the target on every system is looked for.
function Read-CredentialTargets([string[]]$Listing) {
  foreach ($line in $Listing) {
    if ($line -match '(?i)(?:target=|:\s*)(masamong/\S+)\s*$' -and $Matches[1] -ne 'masamong/*') { $Matches[1] }
  }
}

function Get-MasamongCredentials { return @(Read-CredentialTargets @(& cmdkey.exe '/list:masamong/*' 2>$null)) }

# Deletes saved keys and returns those that are still there.
function Remove-MasamongCredentials([string[]]$Targets) {
  foreach ($target in $Targets) { & cmdkey.exe "/delete:$target" | Out-Null }
  $left = @(Get-MasamongCredentials)
  return @($Targets | Where-Object { $left -contains $_ })
}

# What a removal says about the saved keys. With the piped script there is no file to run again.
function Get-RemoveKeysHint([bool]$Piped) {
  $again = 'run this again with -Uninstall -RemoveKeys'
  if ($Piped) { $again = "run & ([scriptblock]::Create((irm https://raw.githubusercontent.com/$repo/main/install.ps1))) -Uninstall -RemoveKeys" }
  return "  Remove them too: $again, or delete them in Control Panel > Credential Manager."
}

# The data folder of this account's service: the one the program names, or the default one when it does not answer.
function Get-DataFolder([string]$Cli) {
  $folder = ''
  if (Test-Path -LiteralPath $Cli -PathType Leaf) {
    try { $folder = [string]((Invoke-Masamong $Cli @('--output', 'json', 'status') | Out-String).Trim() | ConvertFrom-Json -ErrorAction Stop).output.data_root } catch { }
  }
  if ([string]::IsNullOrWhiteSpace($folder)) { $folder = [string](Get-InstanceRoots @() | Select-Object -First 1) }
  return $folder
}

# One lock for the computer: two accounts can use one folder.
function Get-InstallLockName { return 'Global\MasamongInstaller' }

# One installation or removal at a time: a second one would take the files that the first is about to use for leftovers.
# A lock that this window may not open is in use, too: by another account, or by a window with administrator rights.
# Where Windows gives no lock at all, it goes on without one.
function Enter-InstallLock {
  $busy = 'Masamong is being installed or removed in another window. Wait until that is done.'
  try { $lock = New-Object System.Threading.Mutex($false, (Get-InstallLockName)) } catch {
    if ($_.Exception.GetBaseException() -is [UnauthorizedAccessException]) { throw $busy }
    return $null
  }
  try { $alone = $lock.WaitOne(0) } catch { $alone = $true } # the one before was ended without letting go of it
  if ($alone) { return $lock }
  $lock.Dispose()
  throw $busy
}

function Exit-InstallLock($Lock) {
  if ($null -eq $Lock) { return }
  try { $Lock.ReleaseMutex() } catch { }
  $Lock.Dispose()
}

# Used by tests: load the functions above and stop.
if ($env:MASAMONG_INSTALL_LIBRARY -eq '1') { return }

# There is no path when the script is piped into iex.
$here = [string](Get-Field $MyInvocation.MyCommand 'Path')
if ($here) { $here = Split-Path -Parent $here }
$defaultPrefix = ''
if (-not [string]::IsNullOrWhiteSpace($env:LOCALAPPDATA)) { $defaultPrefix = Join-Path $env:LOCALAPPDATA 'Programs\Masamong' }
if ([string]::IsNullOrWhiteSpace($Prefix)) {
  if (-not $defaultPrefix) { throw 'LOCALAPPDATA is not set; pass -Prefix <install-directory>.' }
  $Prefix = $defaultPrefix
}
$dest = Assert-SafePrefix $Prefix
if (-not $Uninstall) { Assert-InstallDirectory $dest -AllowNonEmpty:$Force }

if ($Uninstall) {
  $lock = Enter-InstallLock
  try {
    $dataFolder = Get-DataFolder (Join-Path $dest 'masamong.exe')
    $runningRoots = New-Object 'System.Collections.Generic.List[string]'
    Stop-InstalledPrograms $dest $runningRoots -RemoveAutostart
    Remove-StartMenuShortcut $dest
    $directoryRemoved = Remove-ManagedFiles $dest
    Remove-UserPathEntry $dest
    $env:Path = Remove-PathEntry $env:Path $dest
    if (Has-PathEntry (Get-UserPath).Value $dest) { throw "Uninstall did not remove $dest from the user PATH." }
    if (-not $directoryRemoved) { Write-Host "Removed Masamong-managed files from $dest; kept the directory because it still contains other files." }
    else { Write-Host "Removed Masamong from $dest." }
    if ($dataFolder -and (Test-Path -LiteralPath $dataFolder -PathType Container)) { Write-Host "Your data folder was kept: $dataFolder. Your backups are inside it." }
    # API keys saved in Windows Credential Manager stay unless asked for: they belong to the data folder
    # that was kept, and removing them would leave its settings pointing at nothing.
    $keys = @(Get-MasamongCredentials)
    if ($keys.Count -gt 0 -and $RemoveKeys) {
      $left = @(Remove-MasamongCredentials $keys)
      Write-Host "Removed $($keys.Count - $left.Count) saved key(s) from Windows Credential Manager."
      if ($left.Count -gt 0) { Write-Warning "Windows did not delete $($left -join ', '): delete what is left in Control Panel > Credential Manager." }
    } elseif ($keys.Count -gt 0) {
      Write-Host "$($keys.Count) saved API key(s) remain in Windows Credential Manager (masamong/...)."
      Write-Host (Get-RemoveKeysHint (-not $here))
    } elseif ($RemoveKeys) {
      Write-Host 'No saved Masamong keys were found in Windows Credential Manager.'
    }
  } finally { Exit-InstallLock $lock }
  return
}

$tmp = Join-Path ([IO.Path]::GetTempPath()) ("masamong-install-" + [guid]::NewGuid().ToString('N'))
$runningRoots = New-Object 'System.Collections.Generic.List[string]'
$exeNames = @($script:ProgramNames)
# an older release has no masamong.ico
$noticeNames = @($script:KnownInstallFiles | Where-Object { $exeNames -notcontains $_ })
$installNames = @($exeNames)
$managedFiles = @($exeNames)
$staging = $false # whether the .new files in the folder are ours yet
$lock = Enter-InstallLock
try {
  New-Item -ItemType Directory -Path $tmp -ErrorAction Stop | Out-Null
  $cliSource = Join-Path $tmp 'masamong.exe'
  $daemonSource = Join-Path $tmp 'masamongd.exe'
  $noticesRoot = $here
  $localCli = if ($here) { Join-Path $here 'masamong.exe' } else { '' }
  $localDaemon = if ($here) { Join-Path $here 'masamongd.exe' } else { '' }

  if ($here -and (Test-Path -LiteralPath $localCli -PathType Leaf) -and (Test-Path -LiteralPath $localDaemon -PathType Leaf)) {
    Assert-Copy $localCli $cliSource
    Assert-Copy $localDaemon $daemonSource
  } elseif ($here -and (Test-Path -LiteralPath (Join-Path $here 'go.mod') -PathType Leaf) -and (Get-Command go -ErrorAction SilentlyContinue)) {
    $mod = Get-Content -LiteralPath (Join-Path $here 'go.mod') -Raw
    if ($mod -notmatch '(?m)^go\s+(\d+\.\d+(?:\.\d+)?)\s*$') { throw 'Could not read the required Go version from go.mod.' }
    $required = [version]$Matches[1]
    $installed = Get-GoVersion (& go env GOVERSION)
    if ($installed -lt $required) { throw "Go $required or newer is required (found $installed). Install an update from https://go.dev/dl/." }
    $version = 'dev'
    if (Get-Command git -ErrorAction SilentlyContinue) {
      $gitVersion = (& git -C $here describe --tags --always --dirty 2>$null)
      if ($LASTEXITCODE -eq 0 -and -not [string]::IsNullOrWhiteSpace($gitVersion)) { $version = $gitVersion }
    }
    $ldflags = "-s -w -X masamong/internal/application.Version=$($version.Trim())"
    Push-Location $here
    try {
      & go build -trimpath -ldflags $ldflags -o $cliSource ./cmd/masamong
      if ($LASTEXITCODE -ne 0) { throw 'Building masamong.exe failed.' }
      & go build -trimpath -ldflags $ldflags -o $daemonSource ./cmd/masamongd
      if ($LASTEXITCODE -ne 0) { throw 'Building masamongd.exe failed.' }
    } finally { Pop-Location }
  } else {
    $noticesRoot = Get-ReleaseBinaries $tmp
  }

  foreach ($exe in @($cliSource, $daemonSource)) {
    if (-not (Test-Path -LiteralPath $exe -PathType Leaf)) { throw "Expected installer input is missing: $exe" }
  }
  Unblock-Programs $tmp
  foreach ($exe in @($cliSource, $daemonSource)) { Assert-ProgramRuns $exe $tmp }

  # Everything that can fail without touching the running install happens before it is stopped: the
  # folder is proven writable and the new programs/notices are staged beside the old ones.
  Write-Host 'Installing.'
  Assert-Writable $dest
  $firstInstall = Test-FirstInstall $dest
  $staging = $true
  $repaired = Repair-InterruptedInstall $dest (@($exeNames) + @($noticeNames)) $tmp
  Assert-NoInstallRecoveryFiles $dest (@($exeNames) + @($noticeNames))
  foreach ($name in $exeNames) { Assert-Copy (Join-Path $tmp $name) ((Join-Path $dest $name) + '.new') }
  foreach ($notice in $noticeNames) {
    $source = if ($noticesRoot) { Join-Path $noticesRoot $notice } else { '' }
    if ($source -and (Test-Path -LiteralPath $source -PathType Leaf)) {
      Assert-Copy $source ((Join-Path $dest $notice) + '.new')
      $installNames += $notice
      $managedFiles += $notice
    }
  }
  foreach ($name in $exeNames) {
    $staged = (Join-Path $dest $name) + '.new'
    if (-not (Test-Path -LiteralPath $staged -PathType Leaf)) { throw "Install staging failed: $staged is missing." }
  }
  $pathBefore = Get-UserPath
  $processPathBefore = $env:Path
  $manifestPath = Join-Path $dest $script:ManifestName
  $manifestPreviouslyPresent = Test-Path -LiteralPath $manifestPath -PathType Leaf
  $oldManagedFiles = Read-InstallManifest $dest
  Invoke-InstallTransaction $dest $installNames '.new' $managedFiles $runningRoots $pathBefore $processPathBefore $manifestPreviouslyPresent $oldManagedFiles
  Unblock-Programs $dest
} finally {
  try {
    if ($staging) {
      # the programs last: a folder with nothing but a LICENSE.new would not count as ours
      foreach ($name in @($noticeNames) + @($exeNames)) { Remove-Item -LiteralPath ((Join-Path $dest $name) + '.new') -Force -ErrorAction SilentlyContinue }
    }
    if (Test-Path -LiteralPath $tmp) {
      Remove-Item -LiteralPath $tmp -Recurse -Force -ErrorAction Stop
      if (Test-Path -LiteralPath $tmp) { throw "Installer temporary folder was not removed: $tmp" }
    }
  } finally { Exit-InstallLock $lock }
}

Write-Host "Installed and verified Masamong in $dest."
if ($runningRoots.Count -gt 0) { Write-Host 'Restarted every previously running service with the new version.' }
Add-StartMenuShortcut $dest (Test-SamePath $dest $defaultPrefix)
Show-NextStep (Join-Path $dest 'masamong.exe') $firstInstall ([bool]$NoOpen) (-not $here) ($repaired -and -not $firstInstall -and $runningRoots.Count -eq 0)
