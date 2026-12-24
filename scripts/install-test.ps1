# Checks install.ps1's helpers without touching the real user PATH, install folder or services.
#   powershell -ExecutionPolicy Bypass -File scripts\install-test.ps1
# CI runs it on windows-latest. It exits 1 when a check failed.
$ErrorActionPreference = 'Stop'
$processPathBefore = $env:Path
$realEnvKey = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $false)
$realUserPathBefore = $null
$realUserPathKindBefore = [Microsoft.Win32.RegistryValueKind]::ExpandString
if ($null -ne $realEnvKey) {
  try {
    $realUserPathBefore = $realEnvKey.GetValue('Path', $null, [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
    if ($null -ne $realUserPathBefore) { $realUserPathKindBefore = $realEnvKey.GetValueKind('Path') }
  } finally { $realEnvKey.Close() }
}
$root = Split-Path -Parent $PSScriptRoot
$failures = 0
function Check([bool]$Condition, [string]$Message) {
  if ($Condition) { Write-Host "ok   $Message" } else { Write-Host "FAIL $Message"; $script:failures++ }
}

# A program that writes down what it was asked, and in which folder, and ends with a code.
function New-FakeProgram([string]$Dir, [int]$ExitCode) {
  $path = Join-Path $Dir 'masamong.cmd'
  [IO.File]::WriteAllText($path, "@echo %* in %CD%>`"%~dp0asked.txt`"`r`n@exit $ExitCode`r`n")
  return $path
}

# Whether another PowerShell printed these words. It breaks the text of an error at the width of its window.
function Test-Said([string]$Text, [string]$Words) { return ($Text -replace '\s', '').Contains(($Words -replace '\s', '')) }

$env:MASAMONG_INSTALL_LIBRARY = '1'
$scratchKey = 'Software\MasamongInstallTest-' + [guid]::NewGuid().ToString('N')
$env:MASAMONG_INSTALL_ENV_KEY = $scratchKey
. (Join-Path $root 'install.ps1')
Remove-Item Env:MASAMONG_INSTALL_LIBRARY
$realLoginKey = $script:LoginKey
$script:LoginKey = "$scratchKey\Run"

$tmp = Join-Path ([IO.Path]::GetTempPath()) ('masamong-install-test-' + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $tmp | Out-Null
try {
  # --- WIN-3: the user PATH keeps its type and its unexpanded %VARS% ---
  $key = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey($scratchKey)
  $original = '%USERPROFILE%\bin;C:\x;%SystemRoot%\system32'
  $key.SetValue('Path', $original, [Microsoft.Win32.RegistryValueKind]::ExpandString)
  $key.Close()
  $added = Join-Path $tmp 'apps\Masamong'
  Add-UserPathEntry $added
  $now = Get-UserPath
  Check ($now.Kind -eq [Microsoft.Win32.RegistryValueKind]::ExpandString) 'PATH stays REG_EXPAND_SZ after an add'
  Check ($now.Value -eq ($original + ';' + $added)) 'PATH keeps %USERPROFILE% and %SystemRoot% unexpanded and appends the entry'
  Add-UserPathEntry $added
  Check ((Get-UserPath).Value -eq $now.Value) 'adding the same entry twice does not duplicate it'
  Add-UserPathEntry ($added.ToUpperInvariant() + '\')
  Check ((Get-UserPath).Value -eq $now.Value) 'an entry that differs only in case or trailing slash is recognised'
  Remove-UserPathEntry $added
  $back = Get-UserPath
  Check ($back.Value -eq $original -and $back.Kind -eq [Microsoft.Win32.RegistryValueKind]::ExpandString) 'removing the entry restores the original value and type'
  Check (Has-PathEntry $original (Join-Path $env:USERPROFILE 'bin')) 'a %USERPROFILE% entry is recognised after expansion'

  # --- WIN-4: the folder is proven writable before anything is stopped ---
  $blocker = Join-Path $tmp 'file-not-folder'
  Set-Content -LiteralPath $blocker -Value 'x'
  $message = ''
  try { Assert-Writable (Join-Path $blocker 'sub') } catch { $message = $_.Exception.Message }
  Check ($message -match 'Cannot write to' -and $message -match 'Nothing was stopped') 'an unwritable install folder fails early with advice'
  $okDir = Join-Path $tmp 'writable'
  Assert-Writable $okDir
  Check ((Test-Path $okDir -PathType Container) -and -not (Get-ChildItem -Force $okDir)) 'a writable folder is created and the probe is removed'

  # --- WIN-4: a failed swap puts the old programs back ---
  $dir = Join-Path $tmp 'install'
  New-Item -ItemType Directory -Path $dir | Out-Null
  Set-Content -LiteralPath (Join-Path $dir 'masamong.exe') -Value 'old-cli'
  Set-Content -LiteralPath (Join-Path $dir 'masamongd.exe') -Value 'old-daemon'
  Set-Content -LiteralPath (Join-Path $dir 'masamong.exe.new') -Value 'new-cli'
  # masamongd.exe.new is missing: the second move fails after the first already happened
  $failed = $false
  try { Install-Staged $dir @('masamong.exe', 'masamongd.exe') '.new' } catch { $failed = $true }
  Check $failed 'a swap that cannot finish reports failure'
  Check ((Get-Content (Join-Path $dir 'masamong.exe')) -eq 'old-cli' -and (Get-Content (Join-Path $dir 'masamongd.exe')) -eq 'old-daemon') 'the old programs are back after a failed swap'
  Check (-not (Test-Path (Join-Path $dir 'masamong.exe.old')) -and -not (Test-Path (Join-Path $dir 'masamong.exe.new'))) 'no staging or backup files are left behind'
  Set-Content -LiteralPath (Join-Path $dir 'masamong.exe.new') -Value 'new-cli'
  Set-Content -LiteralPath (Join-Path $dir 'masamongd.exe.new') -Value 'new-daemon'
  Install-Staged $dir @('masamong.exe', 'masamongd.exe') '.new'
  Check ((Get-Content (Join-Path $dir 'masamong.exe')) -eq 'new-cli' -and (Get-Content (Join-Path $dir 'masamongd.exe')) -eq 'new-daemon' -and
         -not (Test-Path (Join-Path $dir 'masamong.exe.old'))) 'a complete swap installs the new programs and removes the backups'

  # --- FA-02: manifests limit uninstall to files Masamong owns ---
  $managed = Join-Path $tmp 'managed-files'
  New-Item -ItemType Directory -Path $managed | Out-Null
  Set-Content -LiteralPath (Join-Path $managed 'masamong.exe') -Value 'owned'
  Set-Content -LiteralPath (Join-Path $managed 'masamongd.exe') -Value 'not-listed'
  Set-Content -LiteralPath (Join-Path $managed 'unrelated.txt') -Value 'keep'
  @{ version = 1; files = @('masamong.exe', '..\outside.txt') } | ConvertTo-Json -Compress | Set-Content -LiteralPath (Join-Path $managed $script:ManifestName)
  $removed = Remove-ManagedFiles $managed
  Check (-not $removed -and -not (Test-Path (Join-Path $managed 'masamong.exe'))) 'uninstall removes the listed Masamong file'
  Check ((Test-Path (Join-Path $managed 'masamongd.exe')) -and (Test-Path (Join-Path $managed 'unrelated.txt'))) 'manifest paths cannot escape and unlisted files stay'
  Remove-Item -LiteralPath (Join-Path $managed 'masamongd.exe') -Force
  $null = Remove-ManagedFiles $managed
  Check ((Test-Path (Join-Path $managed 'unrelated.txt')) -and (Test-Path $managed)) 'uninstall keeps a non-empty shared directory'
  $legacy = Join-Path $tmp 'legacy-install'
  New-Item -ItemType Directory -Path $legacy | Out-Null
  Set-Content -LiteralPath (Join-Path $legacy 'masamong.exe') -Value 'known'
  Set-Content -LiteralPath (Join-Path $legacy 'masamongd.exe') -Value 'known'
  Set-Content -LiteralPath (Join-Path $legacy 'LICENSE') -Value 'known notice'
  Set-Content -LiteralPath (Join-Path $legacy 'other.txt') -Value 'keep'
  $null = Remove-ManagedFiles $legacy
  Check ((Test-Path (Join-Path $legacy 'other.txt')) -and (Test-Path $legacy) -and -not (Test-Path (Join-Path $legacy 'LICENSE'))) 'manifest-free uninstall falls back to known Masamong names only'

  # --- FA-02: broad prefixes and accidental non-empty installs are rejected ---
  $broadRefused = $false
  try { Assert-SafePrefix ([IO.Path]::GetPathRoot($tmp)) | Out-Null } catch { $broadRefused = $true }
  Check $broadRefused 'a drive root is refused for install and uninstall'
  $profileRefused = $false
  try { Assert-SafePrefix $env:USERPROFILE | Out-Null } catch { $profileRefused = $true }
  Check $profileRefused 'the user profile root is refused for install and uninstall'
  foreach ($broadPath in @($env:ProgramFiles, [Environment]::GetEnvironmentVariable('ProgramFiles(x86)'), $env:SystemRoot)) {
    if ([string]::IsNullOrWhiteSpace($broadPath)) { continue }
    $broadPathRefused = $false
    try { Assert-SafePrefix $broadPath | Out-Null } catch { $broadPathRefused = $true }
    Check $broadPathRefused "a Program Files or Windows root is refused for install and uninstall: $broadPath"
  }
  $nonEmpty = Join-Path $tmp 'unmarked-install'
  New-Item -ItemType Directory -Path $nonEmpty | Out-Null
  Set-Content -LiteralPath (Join-Path $nonEmpty 'keep.txt') -Value 'keep'
  $forceRequired = $false
  try { Assert-InstallDirectory $nonEmpty } catch { $forceRequired = $_.Exception.Message -match '-Force' }
  Check $forceRequired 'a non-empty unmarked install folder asks for -Force'
  Assert-InstallDirectory $nonEmpty -AllowNonEmpty

  # --- FA-03: post-stop PATH and startup failures restore the pair and restart prior roots ---
  $oldStop = (Get-Item Function:\Stop-InstalledPrograms).ScriptBlock
  $oldAddPath = (Get-Item Function:\Add-UserPathEntry).ScriptBlock
  $oldStart = (Get-Item Function:\Start-HealthyInstances).ScriptBlock
  $oldInvoke = (Get-Item Function:\Invoke-Masamong).ScriptBlock
  $oldGetProcesses = (Get-Item Function:\Get-InstalledProcesses).ScriptBlock
  try {
    Set-Item Function:\Stop-InstalledPrograms -Value {
      param([string]$InstallDir, [System.Collections.Generic.List[string]]$RunningRoots, [switch]$RemoveAutostart)
      $script:installTestStopCalls++
    }
    Set-Item Function:\Invoke-Masamong -Value {
      param([string]$Exe, [string[]]$Arguments)
      $script:installTestCalls.Add(($Arguments -join ' '))
      if ($Arguments -contains 'status') { return '{"output":{"running":true}}' }
      return '{"ok":true}'
    }
    $pathFailDir = Join-Path $tmp 'transaction-path-failure'
    New-Item -ItemType Directory -Path $pathFailDir | Out-Null
    foreach ($pair in @(@('masamong.exe', 'old-cli', 'new-cli'), @('masamongd.exe', 'old-daemon', 'new-daemon'))) {
      Set-Content -LiteralPath (Join-Path $pathFailDir $pair[0]) -Value $pair[1]
      Set-Content -LiteralPath ((Join-Path $pathFailDir $pair[0]) + '.new') -Value $pair[2]
    }
    $pathFailRoots = New-Object 'System.Collections.Generic.List[string]'
    $pathFailRoots.Add('root-one')
    $beforePath = Get-UserPath
    $beforeProcessPath = $env:Path
    $script:installTestCalls = New-Object 'System.Collections.Generic.List[string]'
    $script:installTestStopCalls = 0
    Set-Item Function:\Add-UserPathEntry -Value { param([string]$Entry) throw 'simulated PATH write failure after install' }
    $pathFailed = $false
    try { Invoke-InstallTransaction $pathFailDir @('masamong.exe', 'masamongd.exe') '.new' @('masamong.exe', 'masamongd.exe') $pathFailRoots $beforePath $beforeProcessPath $false $null }
    catch { $pathFailed = $_.Exception.Message -match 'simulated PATH write failure' }
    Check $pathFailed 'a PATH write failure after the swap reports failure'
    Check ((Get-Content (Join-Path $pathFailDir 'masamong.exe')) -eq 'old-cli' -and (Get-Content (Join-Path $pathFailDir 'masamongd.exe')) -eq 'old-daemon') 'PATH failure restores both previous binaries'
    Check ($script:installTestCalls -contains '--output json --data-root root-one start') 'PATH failure restarts the exact previously running root'
    Check ((Get-UserPath).Value -eq $beforePath.Value -and (Get-UserPath).Kind -eq $beforePath.Kind -and $env:Path -eq $beforeProcessPath) 'PATH failure restores the exact user PATH value, type, and process value'
    Check (-not (Test-Path (Join-Path $pathFailDir $script:ManifestName))) 'a failed install leaves no new ownership manifest'

    $startFailDir = Join-Path $tmp 'transaction-start-failure'
    New-Item -ItemType Directory -Path $startFailDir | Out-Null
    foreach ($pair in @(@('masamong.exe', 'old-cli', 'new-cli'), @('masamongd.exe', 'old-daemon', 'new-daemon'))) {
      Set-Content -LiteralPath (Join-Path $startFailDir $pair[0]) -Value $pair[1]
      Set-Content -LiteralPath ((Join-Path $startFailDir $pair[0]) + '.new') -Value $pair[2]
    }
    $startFailRoots = New-Object 'System.Collections.Generic.List[string]'
    $startFailRoots.Add('root-two')
    $beforePath = Get-UserPath
    $beforeProcessPath = $env:Path
    $script:installTestCalls = New-Object 'System.Collections.Generic.List[string]'
    Set-Item Function:\Add-UserPathEntry -Value {
      param([string]$Entry)
      $current = Get-UserPath
      $newValue = if ([string]::IsNullOrEmpty($current.Value)) { $Entry } else { $current.Value + ';' + $Entry }
      Set-UserPath $newValue $current.Kind
      if (-not (Has-PathEntry $env:Path $Entry)) { $env:Path = $env:Path + ';' + $Entry }
    }
    Set-Item Function:\Invoke-Masamong -Value {
      param([string]$Exe, [string[]]$Arguments)
      $script:installTestCalls.Add(($Arguments -join ' '))
      if (($Arguments -contains 'start') -and ((Get-Content -LiteralPath $Exe -Raw).Trim() -eq 'new-cli')) { throw 'new daemon failed to start' }
      if ($Arguments -contains 'status') { return '{"output":{"running":true}}' }
      return '{"ok":true}'
    }
    $startFailed = $false
    try { Invoke-InstallTransaction $startFailDir @('masamong.exe', 'masamongd.exe') '.new' @('masamong.exe', 'masamongd.exe') $startFailRoots $beforePath $beforeProcessPath $false $null }
    catch { $startFailed = $_.Exception.Message -match 'new daemon failed to start' }
    Check $startFailed 'a new daemon start failure rolls the install back'
    Check ((Get-Content (Join-Path $startFailDir 'masamong.exe')) -eq 'old-cli' -and (Get-Content (Join-Path $startFailDir 'masamongd.exe')) -eq 'old-daemon') 'start failure restores both previous binaries'
    Check (($script:installTestCalls | Where-Object { $_ -eq '--output json --data-root root-two start' }).Count -eq 2) 'start failure restarts the prior root after restoring the old pair'
    Check ((Get-UserPath).Value -eq $beforePath.Value -and (Get-UserPath).Kind -eq $beforePath.Kind -and $env:Path -eq $beforeProcessPath) 'start failure restores the exact PATH snapshot'

    $successDir = Join-Path $tmp 'transaction-success'
    New-Item -ItemType Directory -Path $successDir | Out-Null
    foreach ($pair in @(@('masamong.exe', 'old-cli', 'new-cli'), @('masamongd.exe', 'old-daemon', 'new-daemon'))) {
      Set-Content -LiteralPath (Join-Path $successDir $pair[0]) -Value $pair[1]
      Set-Content -LiteralPath ((Join-Path $successDir $pair[0]) + '.new') -Value $pair[2]
    }
    $successRoots = New-Object 'System.Collections.Generic.List[string]'
    $beforePath = Get-UserPath
    $beforeProcessPath = $env:Path
    $null = Invoke-InstallTransaction $successDir @('masamong.exe', 'masamongd.exe') '.new' @('masamong.exe', 'masamongd.exe') $successRoots $beforePath $beforeProcessPath $false $null
    $writtenManifest = @(Read-InstallManifest $successDir)
    Check ((Get-Content (Join-Path $successDir 'masamong.exe')) -eq 'new-cli' -and $writtenManifest.Count -eq 2 -and $writtenManifest -contains 'masamongd.exe') 'a successful install commits the new pair and its ownership manifest'
    Check (-not (Test-Path (Join-Path $successDir 'masamong.exe.old'))) 'successful health checks allow old executable backups to be removed'
    Remove-UserPathEntry $successDir
    $env:Path = $beforeProcessPath
    Check ((Get-UserPath).Value -eq $beforePath.Value) 'the entry of the successful install is taken out again'

    # --- undoing an update takes out only what it added: another program can have written the PATH meanwhile ---
    Set-Item Function:\Start-HealthyInstances -Value { throw 'simulated start failure' }
    Set-Item Function:\Add-UserPathEntry -Value {
      param([string]$Entry)
      & $oldAddPath $Entry
      $now = Get-UserPath
      Set-UserPath ($now.Value + ';C:\Other Program') $now.Kind
    }
    foreach ($case in @(
      @{ Before = '%USERPROFILE%\bin;C:\x'; After = '%USERPROFILE%\bin;C:\x;C:\Other Program' },
      @{ Before = 'C:\x;INSTALL'; After = 'C:\x;INSTALL;C:\Other Program' },
      @{ Before = ''; After = 'C:\Other Program' })) {
      $undoDir = Join-Path $tmp ('undo-' + [guid]::NewGuid().ToString('N'))
      New-Item -ItemType Directory -Path $undoDir | Out-Null
      foreach ($name in $script:ProgramNames) { Set-Content -LiteralPath ((Join-Path $undoDir $name) + '.new') -Value 'new' }
      Set-UserPath $case.Before.Replace('INSTALL', $undoDir) ExpandString
      $undoRoots = New-Object 'System.Collections.Generic.List[string]'
      $undoRoots.Add('root-one')
      try { Invoke-InstallTransaction $undoDir $script:ProgramNames '.new' $script:ProgramNames $undoRoots (Get-UserPath) $beforeProcessPath $false $null } catch { }
      Check ((Get-UserPath).Value -ceq $case.After.Replace('INSTALL', $undoDir) -and (Get-UserPath).Kind -eq 'ExpandString' -and $env:Path -eq $beforeProcessPath) "undone with the PATH '$($case.Before)' before: the entry of another program stays ($((Get-UserPath).Value))"
    }
    Set-Item Function:\Add-UserPathEntry -Value $oldAddPath
    Set-UserPath '' ExpandString
    $undoRoots = New-Object 'System.Collections.Generic.List[string]'
    $undoRoots.Add('root-one')
    foreach ($name in $script:ProgramNames) { Set-Content -LiteralPath ((Join-Path $undoDir $name) + '.new') -Value 'new' }
    try { Invoke-InstallTransaction $undoDir $script:ProgramNames '.new' $script:ProgramNames $undoRoots (Get-UserPath) $beforeProcessPath $false $null } catch { }
    Check ($null -eq (Get-UserPath).Value) 'undone where there was no user PATH before: there is none again'
    Set-UserPath $beforePath.Value $beforePath.Kind
    Set-Item Function:\Start-HealthyInstances -Value $oldStart

    # --- the check of the new program stays away from the data folder that is in use ---
    $seenRoots = New-Object 'System.Collections.Generic.List[string]'
    Set-Item Function:\Invoke-Masamong -Value {
      param([string]$Exe, [string[]]$Arguments)
      $script:installTestSeenRoots.Add([string]$env:MASAMONG_DATA_ROOT)
      if ($script:installTestCheckFails) { throw 'the program does not start' }
      return '{"ok":true}'
    }
    $script:installTestSeenRoots = $seenRoots
    $liveRoot = Join-Path $tmp 'live-root'
    New-Item -ItemType Directory -Path $liveRoot | Out-Null
    $env:MASAMONG_DATA_ROOT = $liveRoot
    $script:installTestCheckFails = $false
    Assert-ProgramRuns 'masamong.exe' $tmp
    Check ($seenRoots.Count -eq 1 -and $seenRoots[0] -ne $liveRoot -and -not (Test-Path -LiteralPath $seenRoots[0])) 'the new program is checked with a data folder that does not exist'
    Check ($env:MASAMONG_DATA_ROOT -eq $liveRoot) 'the data folder variable is restored after the check'
    $script:installTestCheckFails = $true
    $checkFailed = $false
    try { Assert-ProgramRuns 'masamong.exe' $tmp } catch { $checkFailed = $true; $checkMessage = $_.Exception.Message }
    Check ($checkMessage.StartsWith('Windows or your antivirus did not let masamong.exe start, so nothing was installed.') -and
           $checkMessage.Contains('Troubleshooting#windows-blocks-masamong') -and $checkMessage.EndsWith('the program does not start')) "a program that is blocked is named with what helps, before the original error ($checkMessage)"
    Check ($checkFailed -and $env:MASAMONG_DATA_ROOT -eq $liveRoot) 'a program that does not start fails the check and the variable is restored'
    Remove-Item Env:MASAMONG_DATA_ROOT
    $script:installTestCheckFails = $false
    Assert-ProgramRuns 'masamong.exe' $tmp
    Check (-not (Test-Path Env:MASAMONG_DATA_ROOT)) 'a variable that was not set is not left behind'

    # --- the service program is tried, too: an antivirus often stops just that one ---
    foreach ($case in @(
      @{ Says = 'it is not let start'; Named = $true }, # what PowerShell says in the language of the system
      @{ Says = "'masamongd.exe --version' failed with exit code -1073741790. "; Named = $true }, # ended by Windows
      @{ Says = "'masamongd.exe --version' failed with exit code 2. flag provided but not defined: -version"; Named = $false })) {
      $script:installTestSays = $case.Says
      Set-Item Function:\Invoke-Masamong -Value { param([string]$Exe, [string[]]$Arguments) throw $script:installTestSays }
      $checkMessage = ''
      try { Assert-ProgramRuns 'masamongd.exe' $tmp } catch { $checkMessage = $_.Exception.Message }
      Check ($checkMessage.StartsWith('Windows or your antivirus did not let masamongd.exe start') -eq $case.Named -and [bool]$checkMessage -eq $case.Named) "masamongd.exe that ends with '$($case.Says)' is $(if ($case.Named) { 'named as blocked' } else { 'a program that starts' })"
      $checkMessage = ''
      try { Assert-ProgramRuns 'masamong.exe' $tmp } catch { $checkMessage = $_.Exception.Message }
      Check ($checkMessage.StartsWith('Windows or your antivirus did not let masamong.exe start')) "masamong.exe that ends with '$($case.Says)' is named as blocked"
    }
    Set-Item Function:\Invoke-Masamong -Value $oldInvoke
    $notAProgram = Join-Path $tmp 'masamongd.exe'
    Set-Content -LiteralPath $notAProgram -Value 'x'
    $checkMessage = ''
    try { Assert-ProgramRuns $notAProgram $tmp } catch { $checkMessage = $_.Exception.Message }
    Check ($checkMessage.StartsWith('Windows or your antivirus did not let masamongd.exe start')) "a masamongd.exe that Windows cannot run is named ($checkMessage)"

    # --- FA-04: two custom roots are both stopped and restarted with --data-root ---
    $multiDir = Join-Path $tmp 'transaction-two-roots'
    New-Item -ItemType Directory -Path $multiDir | Out-Null
    Set-Content -LiteralPath (Join-Path $multiDir 'masamong.exe') -Value 'cli'
    Set-Content -LiteralPath (Join-Path $multiDir 'masamongd.exe') -Value 'daemon'
    $rootOne = Join-Path $tmp 'custom root one'
    $rootTwo = Join-Path $tmp 'custom root two'
    New-Item -ItemType Directory -Path $rootOne,$rootTwo | Out-Null
    $env:MASAMONG_DATA_ROOT = Join-Path $tmp 'missing-default-root'
    $script:installTestProcesses = @(
      [pscustomobject]@{ ExecutablePath = Join-Path $multiDir 'masamongd.exe'; CommandLine = "masamongd.exe --data-root `"$rootOne`"" },
      [pscustomobject]@{ ExecutablePath = Join-Path $multiDir 'masamongd.exe'; CommandLine = "masamongd.exe --data-root `"$rootTwo`"" })
    Set-Item Function:\Get-InstalledProcesses -Value {
      param([string]$CliPath, [string]$DaemonPath)
      return @($script:installTestProcesses)
    }
    Set-Item Function:\Invoke-Masamong -Value {
      param([string]$Exe, [string[]]$Arguments)
      $script:installTestCalls.Add(($Arguments -join ' '))
      if ($Arguments -contains 'status') { return '{"output":{"running":true}}' }
      if ($Arguments -contains 'stop') {
        $rootIndex = [Array]::IndexOf($Arguments, '--data-root') + 1
        $stoppedRoot = $Arguments[$rootIndex]
        $script:installTestProcesses = @($script:installTestProcesses | Where-Object { $_.CommandLine -notlike "*$stoppedRoot*" })
      }
      return '{"ok":true}'
    }
    $multiRoots = New-Object 'System.Collections.Generic.List[string]'
    $script:installTestCalls = New-Object 'System.Collections.Generic.List[string]'
    Set-Item Function:\Stop-InstalledPrograms -Value $oldStop
    $told = @(Stop-InstalledPrograms $multiDir $multiRoots 6>&1 | ForEach-Object { "$_" })
    Check (($told -join '|') -eq 'Stopping the running bot. This can take up to a minute.') "a person hears that the running bot is stopped (told: $($told -join ' | '))"
    Check ($multiRoots.Count -eq 2 -and $multiRoots.Contains($rootOne) -and $multiRoots.Contains($rootTwo)) "the stop snapshot contains both running custom roots (got: $($multiRoots -join ', '))"
    Check (($script:installTestCalls | Where-Object { $_ -match '--data-root .* stop$' }).Count -eq 2) "each custom root receives its own graceful stop (calls: $($script:installTestCalls -join ' | '))"
    $script:installTestCalls.Clear()
    Start-HealthyInstances (Join-Path $multiDir 'masamong.exe') @($multiRoots)
    $starts = @($script:installTestCalls | Where-Object { $_ -match '--data-root .* start$' })
    Check ($starts.Count -eq 2 -and ($starts -join ' ') -match [regex]::Escape($rootOne) -and ($starts -join ' ') -match [regex]::Escape($rootTwo)) "each custom root is started and health-checked with --data-root (calls: $($starts -join ' | '))"

    # --- a service that is still starting is waited for, not ended in the middle of its work ---
    $slowDir = Join-Path $tmp 'transaction-slow-start'
    New-Item -ItemType Directory -Path $slowDir | Out-Null
    Set-Content -LiteralPath (Join-Path $slowDir 'masamong.exe') -Value 'cli'
    $script:installTestProcesses = @(
      [pscustomobject]@{ ExecutablePath = Join-Path $slowDir 'masamongd.exe'; CommandLine = "masamongd.exe --data-root `"$rootOne`"" })
    $script:installTestStartingAnswers = 2
    Set-Item Function:\Invoke-Masamong -Value {
      param([string]$Exe, [string[]]$Arguments)
      $script:installTestCalls.Add(($Arguments -join ' '))
      if ($Arguments -contains 'status') {
        if ($script:installTestStartingAnswers -gt 0) {
          $script:installTestStartingAnswers--
          return '{"output":{"running":false,"starting":true}}'
        }
        return '{"output":{"running":true,"starting":false}}'
      }
      if ($Arguments -contains 'stop') { $script:installTestProcesses = @() }
      return '{"ok":true}'
    }
    $slowRoots = New-Object 'System.Collections.Generic.List[string]'
    $script:installTestCalls = New-Object 'System.Collections.Generic.List[string]'
    Stop-InstalledPrograms $slowDir $slowRoots
    $slowStops = @($script:installTestCalls | Where-Object { $_ -match '--data-root .* stop$' })
    Check ($slowRoots.Count -eq 1 -and $slowRoots.Contains($rootOne) -and $slowStops.Count -eq 1) "a service that is starting is stopped once it is up (calls: $($script:installTestCalls -join ' | '))"
    $script:installTestStartingAnswers = 1000
    $slowMessage = ''
    try { $null = Get-SettledStatus (Join-Path $slowDir 'masamong.exe') $rootOne 1 } catch { $slowMessage = $_.Exception.Message }
    Check ($slowMessage -match 'still starting') 'a service that never comes up ends the wait with a reason'
    Remove-Variable installTestStartingAnswers -Scope Script -ErrorAction SilentlyContinue

    # --- an installed version from before the starting state: its service is known by the process ---
    # installTestAnswers holds one status after the other (the last one stays); a process that is ended by force is noted
    $olderCli = Join-Path $slowDir 'masamong.exe'
    $service = [pscustomobject]@{ ProcessId = 41; ExecutablePath = Join-Path $slowDir 'masamongd.exe'; CommandLine = "masamongd.exe --web --data-root `"$rootOne`"" }
    $supervisor = [pscustomobject]@{ ProcessId = 40; ExecutablePath = $service.ExecutablePath; CommandLine = "masamongd.exe --supervise --data-root `"$rootOne`" --web" }
    $icon = [pscustomobject]@{ ProcessId = 42; ExecutablePath = $olderCli; CommandLine = "`"masamong.exe`" `"--data-root`" `"$rootOne`" `"tray`"" }
    Set-Item Function:\Invoke-Masamong -Value {
      param([string]$Exe, [string[]]$Arguments)
      $script:installTestCalls.Add(($Arguments -join ' '))
      if ($Arguments -contains 'status') {
        $answer = $script:installTestAnswers[0]
        if ($script:installTestAnswers.Count -gt 1) { $script:installTestAnswers.RemoveAt(0) }
        return '{"output":' + $answer + '}'
      }
      if ($Arguments -contains 'stop') { $script:installTestProcesses = @() }
      return '{"ok":true}'
    }
    Set-Item Function:\Stop-Process -Value {
      param([int]$Id, [switch]$Force)
      $script:installTestEnded.Add($Id)
      $script:installTestProcesses = @($script:installTestProcesses | Where-Object { $_.ProcessId -ne $Id })
    }
    function Reset-InstallTest($Processes, [string[]]$Answers) {
      $script:installTestProcesses = @($Processes)
      $script:installTestAnswers = New-Object 'System.Collections.Generic.List[string]'
      foreach ($answer in $Answers) { $script:installTestAnswers.Add($answer) }
      $script:installTestCalls = New-Object 'System.Collections.Generic.List[string]'
      $script:installTestEnded = New-Object 'System.Collections.Generic.List[int]'
    }
    function Get-InstallTestStops { return @($script:installTestCalls | Where-Object { $_ -match ' stop$' }).Count }

    Reset-InstallTest @($supervisor, $service) @('{"running":false}', '{"running":false}', '{"running":true}')
    $olderRoots = New-Object 'System.Collections.Generic.List[string]'
    Stop-InstalledPrograms $slowDir $olderRoots
    Check ($olderRoots.Contains($rootOne) -and (Get-InstallTestStops) -eq 1 -and $script:installTestEnded.Count -eq 0) "a starting service of an older version is stopped once it is up (calls: $($script:installTestCalls -join ' | '))"
    Reset-InstallTest @($supervisor, $service) @('{"running":false}', '{"running":true}')
    $strictMessage = ''
    try { & { Set-StrictMode -Version Latest; Stop-InstalledPrograms $slowDir $olderRoots } } catch { $strictMessage = $_.Exception.Message }
    Check ($strictMessage -eq '' -and (Get-InstallTestStops) -eq 1) "the same goes in a window with Set-StrictMode ($strictMessage)"
    Check ($null -eq (Get-Field $null 'x') -and $null -eq (Get-Field ([pscustomobject]@{ y = 1 }) 'x') -and (Get-Field ([pscustomobject]@{ x = $false }) 'x') -eq $false) 'a field that is not there is nothing'

    Reset-InstallTest @($service) @('{"running":false}')
    $olderMessage = ''
    try { $null = Get-SettledStatus $olderCli $rootOne 1 } catch { $olderMessage = $_.Exception.Message }
    Check ($olderMessage -match 'still starting' -and $olderMessage -match 'console turned off') "a service of an older version that never comes up ends the wait with a reason ($olderMessage)"
    $env:MASAMONG_DATA_ROOT = $rootOne
    $script:installTestProcesses = @([pscustomobject]@{ ProcessId = 43; ExecutablePath = $service.ExecutablePath; CommandLine = 'masamongd.exe --web' })
    $olderMessage = ''
    try { $null = Get-SettledStatus $olderCli $rootOne 1 } catch { $olderMessage = $_.Exception.Message }
    Check ($olderMessage -match 'still starting') 'a service whose command line names no folder counts for the default one'
    $env:MASAMONG_DATA_ROOT = Join-Path $tmp 'missing-default-root'
    Check ((Get-SettledStatus $olderCli $rootTwo 1).output.running -eq $false) 'the service of another data folder is not waited for'

    Reset-InstallTest @($icon, $supervisor) @('{"running":false}')
    $told = @(Stop-InstalledPrograms $slowDir $olderRoots -GraceSeconds 1 6>&1)
    Check ($told.Count -eq 0) 'nothing is said about a bot that does not run'
    Check ($olderRoots.Count -eq 0 -and ($script:installTestEnded -join ',') -eq '42,40' -and (Get-InstallTestStops) -eq 0) "an icon without a service, or a supervisor between two starts, does not hold an update up (calls: $($script:installTestCalls -join ' | '))"

    # --- by force ends only what was asked to stop ---
    Reset-InstallTest @($supervisor, $service) @('{"running":false,"starting":false}', '{"running":false,"starting":true}', '{"running":true,"starting":false}')
    Stop-InstalledPrograms $slowDir $olderRoots -GraceSeconds 1
    Check ($olderRoots.Count -eq 1 -and $olderRoots.Contains($rootOne) -and (Get-InstallTestStops) -eq 1 -and $script:installTestEnded.Count -eq 0) "a service that starts in the meantime is asked once it is up, not ended by force (calls: $($script:installTestCalls -join ' | '))"
    Reset-InstallTest @($supervisor, $service, $icon) @('{"running":true,"starting":false}')
    Set-Item Function:\Invoke-Masamong -Value {
      param([string]$Exe, [string[]]$Arguments)
      if ($Arguments -contains 'status') { return '{"output":{"running":true,"starting":false}}' }
      return '{"ok":true}' # it takes the request and does not end
    }
    Stop-InstalledPrograms $slowDir $olderRoots -GraceSeconds 1
    Check ($script:installTestEnded.Count -eq 3) 'a service that does not end after it was asked to is ended, as before'

    # --- without masamong.exe nothing can be asked: only a service that is up has left its record ---
    $bareDir = Join-Path $tmp 'transaction-no-cli'
    New-Item -ItemType Directory -Path $bareDir | Out-Null
    $bare = [pscustomobject]@{ ProcessId = 46; ExecutablePath = Join-Path $bareDir 'masamongd.exe'; CommandLine = $service.CommandLine }
    Reset-InstallTest @($bare) @('{"running":true}')
    $bareMessage = ''
    try { Stop-InstalledPrograms $bareDir $olderRoots -GraceSeconds 1 } catch { $bareMessage = $_.Exception.Message }
    Check ($bareMessage -match 'still starting' -and $script:installTestEnded.Count -eq 0) "without masamong.exe a starting service is not ended by force ($bareMessage)"
    Set-Content -LiteralPath (Join-Path $rootOne 'daemon.json') -Value '{}'
    Stop-InstalledPrograms $bareDir $olderRoots -GraceSeconds 1
    Remove-Item -LiteralPath (Join-Path $rootOne 'daemon.json')
    Check ($script:installTestEnded.Count -eq 1 -and $script:installTestCalls.Count -eq 0) 'without masamong.exe a service that is up is ended, as before'

    # --- a service without its console takes no stop request: it is refused before anything is stopped ---
    Reset-InstallTest @($service) @('{"running":true,"starting":false,"console":false}')
    Set-Item Function:\Invoke-Masamong -Value {
      param([string]$Exe, [string[]]$Arguments)
      $script:installTestCalls.Add(($Arguments -join ' '))
      if ($Arguments -contains 'status') { return '{"output":{"running":true,"starting":false,"console":false}}' }
      return '{"ok":true}'
    }
    $consoleMessage = ''
    try { Stop-InstalledPrograms $slowDir $olderRoots -RemoveAutostart -GraceSeconds 1 } catch { $consoleMessage = $_.Exception.Message }
    $consoleChanges = @($script:installTestCalls | Where-Object { $_ -notmatch ' status$' })
    Check ($consoleMessage -match 'console turned off' -and $olderRoots.Count -eq 0 -and $consoleChanges.Count -eq 0 -and $script:installTestEnded.Count -eq 0) "a service without its console is refused with a reason ($consoleMessage; calls: $($script:installTestCalls -join ' | '))"

    # --- the processes of this installation, an icon that was started at login (every argument in quotes) among them ---
    Set-Item Function:\Get-CimInstance -Value {
      return @($script:installTestProcesses)
    }
    $script:installTestProcesses = @($supervisor, $service, $icon,
      [pscustomobject]@{ ProcessId = 44; ExecutablePath = $olderCli; CommandLine = 'masamong.exe status' },
      [pscustomobject]@{ ProcessId = 45; ExecutablePath = 'C:\elsewhere\masamongd.exe'; CommandLine = 'masamongd.exe --web' })
    $listed = @(& $oldGetProcesses $olderCli (Join-Path $slowDir 'masamongd.exe') | ForEach-Object { $_.ProcessId })
    Check (($listed -join ',') -eq '40,41,42') "the services and icons of this installation are found (got: $($listed -join ', '))"
    Check (@(Get-InstanceRoots @($icon)) -contains $rootOne) 'the data folder of an icon that was started at login is read'

    # --- two installations with one data folder: what belongs to the other one is left alone ---
    Check ($realLoginKey -eq 'Software\Microsoft\Windows\CurrentVersion\Run') 'the entries that start at login are looked for where Windows has them'
    $movedDir = Join-Path $tmp 'moved from'
    $keptDir = Join-Path $tmp 'moved to'
    foreach ($folder in @($movedDir, $keptDir)) {
      New-Item -ItemType Directory -Path $folder | Out-Null
      foreach ($name in $script:ProgramNames) { Set-Content -LiteralPath (Join-Path $folder $name) -Value 'x' }
      Start-Sleep -Milliseconds 50 # two installations are never created at the same moment
    }
    Set-Item Function:\Get-InstalledProcesses -Value $oldGetProcesses
    Set-Item Function:\Invoke-Masamong -Value {
      param([string]$Exe, [string[]]$Arguments)
      $script:installTestCalls.Add(($Arguments -join ' '))
      if ($Arguments -contains 'status') { return '{"output":' + $script:installTestAnswers[0] + '}' }
      if ($Arguments -contains 'stop') { $script:installTestProcesses = @() }
      return '{"ok":true}'
    }
    $env:MASAMONG_DATA_ROOT = $rootOne
    $atLogin = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey($script:LoginKey)
    try {
      foreach ($case in @(
        @{ Case = 'both are of the other one'; Service = $keptDir; Login = $keptDir; Stops = 0; Offs = 0 },
        @{ Case = 'the service is of the other one'; Service = $keptDir; Login = $movedDir; Stops = 0; Offs = 1 },
        @{ Case = 'the entry at login is of the other one'; Service = $movedDir; Login = $keptDir; Stops = 1; Offs = 0 },
        @{ Case = 'the entry at login is of a folder that is gone'; Service = $movedDir; Login = (Join-Path $tmp 'gone'); Stops = 1; Offs = 0 },
        @{ Case = 'both are of this one'; Service = $movedDir; Login = $movedDir; Stops = 1; Offs = 1 },
        @{ Case = 'nothing starts at login'; Service = $movedDir; Login = ''; Stops = 1; Offs = 1 },
        @{ Case = 'Windows does not name the program of the service'; Service = ''; Login = $movedDir; Stops = 1; Offs = 1 })) {
        $running = [pscustomobject]@{ ProcessId = 51; ExecutablePath = $null; CommandLine = $null }
        if ($case.Service) {
          $running.ExecutablePath = Join-Path $case.Service 'masamongd.exe'
          $running.CommandLine = "`"$($running.ExecutablePath)`" --web --data-root `"$rootOne`""
        }
        foreach ($name in @($atLogin.GetValueNames())) { $atLogin.DeleteValue($name, $false) }
        $atLogin.SetValue('Other Program', '"C:\Other\other.exe" "--data-root" "' + $rootOne + '"')
        $atLogin.SetValue('Masamong-00000000', '"' + (Join-Path $keptDir 'masamong.exe') + '" "--data-root" "' + $rootTwo + '" "tray"')
        if ($case.Login) { $atLogin.SetValue('Masamong-1a2b3c4d', '"' + (Join-Path $case.Login 'masamong.exe') + '" "--data-root" "' + $rootOne + '" "tray"') }
        Reset-InstallTest @($running) @('{"running":true,"starting":false,"pid":51}')
        $said = @(Stop-InstalledPrograms $movedDir $olderRoots -RemoveAutostart -GraceSeconds 1 6>&1 | ForEach-Object { "$_" }) -join "`n"
        $offs = @($script:installTestCalls | Where-Object { $_ -match ' autostart off$' }).Count
        $words = if ($case.Stops) { 'Stopping the running bot. This can take up to a minute.' } else { "The bot goes on running from $keptDir." }
        Check ((Get-InstallTestStops) -eq $case.Stops -and $offs -eq $case.Offs -and $olderRoots.Count -eq $case.Stops -and $script:installTestEnded.Count -eq 0 -and $said -eq $words) "two installations, $($case.Case): stopped $(Get-InstallTestStops), taken from the login $offs ($said)"
      }

      # an update does not start the bot of the other installation from its own folder
      Reset-InstallTest @([pscustomobject]@{ ProcessId = 51; ExecutablePath = Join-Path $keptDir 'masamongd.exe'; CommandLine = 'masamongd.exe --web' }) @('{"running":true,"starting":false,"pid":51}')
      foreach ($name in $script:ProgramNames) { Set-Content -LiteralPath ((Join-Path $movedDir $name) + '.new') -Value 'new' }
      $null = Invoke-InstallTransaction $movedDir $script:ProgramNames '.new' $script:ProgramNames $olderRoots (Get-UserPath) $env:Path $false $null
      Check (@($script:installTestCalls | Where-Object { $_ -notmatch ' status$' }).Count -eq 0 -and (Get-Content -LiteralPath (Join-Path $movedDir 'masamongd.exe')) -eq 'new') "an update leaves the bot of another installation as it is (calls: $($script:installTestCalls -join ' | '))"
      Remove-UserPathEntry $movedDir
      $env:Path = $processPathBefore
    } finally { $atLogin.Close() }
    Remove-Item Function:\Get-CimInstance, Function:\Stop-Process, Function:\Reset-InstallTest, Function:\Get-InstallTestStops
    Set-Item Function:\Get-InstalledProcesses -Value { param([string]$CliPath, [string]$DaemonPath) return @($script:installTestProcesses) }
    $env:MASAMONG_DATA_ROOT = Join-Path $tmp 'missing-default-root'

    $partialDir = Join-Path $tmp 'transaction-partial-stop'
    New-Item -ItemType Directory -Path $partialDir | Out-Null
    Set-Content -LiteralPath (Join-Path $partialDir 'masamong.exe') -Value 'old-cli'
    Set-Content -LiteralPath (Join-Path $partialDir 'masamongd.exe') -Value 'old-daemon'
    Set-Content -LiteralPath ((Join-Path $partialDir 'masamong.exe') + '.new') -Value 'new-cli'
    Set-Content -LiteralPath ((Join-Path $partialDir 'masamongd.exe') + '.new') -Value 'new-daemon'
    $script:installTestProcesses = @(
      [pscustomobject]@{ ExecutablePath = Join-Path $partialDir 'masamongd.exe'; CommandLine = "masamongd.exe --data-root `"$rootOne`"" },
      [pscustomobject]@{ ExecutablePath = Join-Path $partialDir 'masamongd.exe'; CommandLine = "masamongd.exe --data-root `"$rootTwo`"" })
    $script:installTestCalls = New-Object 'System.Collections.Generic.List[string]'
    $script:failStopRoot = $rootTwo
    Set-Item Function:\Invoke-Masamong -Value {
      param([string]$Exe, [string[]]$Arguments)
      $script:installTestCalls.Add(($Arguments -join ' '))
      if ($Arguments -contains 'status') { return '{"output":{"running":true}}' }
      if ($Arguments -contains 'stop') {
        $rootIndex = [Array]::IndexOf($Arguments, '--data-root') + 1
        $stoppedRoot = $Arguments[$rootIndex]
        if ($stoppedRoot -eq $script:failStopRoot) { throw 'simulated second stop failure' }
        $script:installTestProcesses = @($script:installTestProcesses | Where-Object { $_.CommandLine -notlike "*$stoppedRoot*" })
      }
      return '{"ok":true}'
    }
    $partialRoots = New-Object 'System.Collections.Generic.List[string]'
    $beforePath = Get-UserPath
    $beforeProcessPath = $env:Path
    $partialFailed = $false
    try { Invoke-InstallTransaction $partialDir @('masamong.exe', 'masamongd.exe') '.new' @('masamong.exe', 'masamongd.exe') $partialRoots $beforePath $beforeProcessPath $false $null }
    catch { $partialFailed = $_.Exception.Message -match 'simulated second stop failure' }
    $partialStarts = @($script:installTestCalls | Where-Object { $_ -match '--data-root .* start$' })
    Check $partialFailed 'a failure while stopping the second instance is reported'
    Check ($partialRoots.Count -eq 2 -and (Get-Content (Join-Path $partialDir 'masamong.exe')) -eq 'old-cli') 'a partial stop keeps the full original root snapshot and old binary pair'
    Check ($partialStarts.Count -eq 2 -and ($partialStarts -join ' ') -match [regex]::Escape($rootOne) -and ($partialStarts -join ' ') -match [regex]::Escape($rootTwo)) 'a partial stop restarts exactly both roots with --data-root'
    Remove-Item -LiteralPath ((Join-Path $partialDir 'masamong.exe') + '.new'),((Join-Path $partialDir 'masamongd.exe') + '.new') -Force
    Remove-Variable failStopRoot -Scope Script -ErrorAction SilentlyContinue
  } finally {
    Set-Item Function:\Stop-InstalledPrograms -Value $oldStop
    Set-Item Function:\Add-UserPathEntry -Value $oldAddPath
    Set-Item Function:\Start-HealthyInstances -Value $oldStart
    Set-Item Function:\Invoke-Masamong -Value $oldInvoke
    Set-Item Function:\Get-InstalledProcesses -Value $oldGetProcesses
    foreach ($name in @('Get-CimInstance', 'Stop-Process')) { Remove-Item "Function:\$name" -ErrorAction SilentlyContinue }
    Remove-Item Env:MASAMONG_DATA_ROOT -ErrorAction SilentlyContinue
  }

  # --- WIN-9: stderr output does not fail a command that succeeded ---
  $out = @(Invoke-Masamong 'cmd.exe' @('/c', 'echo to-stdout& echo to-stderr 1>&2'))
  Check ($out.Count -eq 1 -and "$($out[0])".Trim() -eq 'to-stdout') 'stderr is kept out of the returned output and does not throw'
  $threw = ''
  try { $null = Invoke-Masamong 'cmd.exe' @('/c', 'echo broken 1>&2& exit 3') } catch { $threw = $_.Exception.Message }
  Check ($threw -match 'exit code 3' -and $threw -match 'broken') 'a failing command reports its exit code and stderr'

  # --- the Start menu entry itself, in a Start menu of the test ---
  $appDataBefore = $env:APPDATA
  $env:APPDATA = Join-Path $tmp 'appdata'
  try {
    $entry = Get-StartMenuPath
    $menuDir = Join-Path $tmp 'menu install'
    $otherDir = Join-Path $tmp 'menu other'
    foreach ($folder in @($menuDir, $otherDir)) {
      New-Item -ItemType Directory -Path $folder | Out-Null
      Set-Content -LiteralPath (Join-Path $folder 'masamong.exe') -Value 'x'
    }
    Add-StartMenuShortcut $menuDir $false
    $made = (New-Object -ComObject WScript.Shell).CreateShortcut($entry)
    Check ((Test-Path -LiteralPath $entry) -and (Test-SamePath $made.TargetPath (Join-Path $menuDir 'masamong.exe')) -and $made.Arguments -eq 'open' -and
           (Test-SamePath $made.WorkingDirectory $menuDir) -and $made.WindowStyle -eq 7) "the Start menu entry runs 'masamong open' in a minimised window (target: $($made.TargetPath))"
    Check ($made.IconLocation -like '*masamong.exe,0') 'without an icon file the entry shows the icon of the program'
    Set-Content -LiteralPath (Join-Path $menuDir 'masamong.ico') -Value 'x'
    Add-StartMenuShortcut $menuDir $false
    Check ((New-Object -ComObject WScript.Shell).CreateShortcut($entry).IconLocation -like '*masamong.ico,0') 'the entry shows the icon file of the installation'
    Add-StartMenuShortcut $otherDir $false
    Check (Test-SamePath (Get-ShortcutFolder $entry) $menuDir) 'another installation in a folder of its own does not take the entry'
    Check ((Test-InStartMenu $menuDir) -and -not (Test-InStartMenu $otherDir)) 'only the installation that the entry starts says that it is in the Start menu'
    Remove-StartMenuShortcut $otherDir
    Check (Test-Path -LiteralPath $entry) 'the removal of another installation leaves the entry'
    Add-StartMenuShortcut $otherDir $true
    Check (Test-SamePath (Get-ShortcutFolder $entry) $otherDir) 'an installation in the usual folder takes the entry'
    Remove-StartMenuShortcut $otherDir
    Check (-not (Test-Path -LiteralPath $entry) -and -not (Test-InStartMenu $otherDir)) 'a removal takes its own entry out of the Start menu'
    $env:APPDATA = ''
    $menuWarnings = @(Add-StartMenuShortcut $menuDir $true 3>&1)
    Check ($menuWarnings.Count -eq 1 -and "$($menuWarnings[0])" -match 'could not be added') 'an entry that cannot be made is a warning'
  } finally { $env:APPDATA = $appDataBefore }

  # --- a downloaded program loses the mark that makes Windows ask about it or stop it ---
  $markedDir = Join-Path $tmp 'downloaded'
  New-Item -ItemType Directory -Path $markedDir | Out-Null
  $marked = Join-Path $markedDir 'masamong.exe'
  Set-Content -LiteralPath $marked -Value 'x'
  Set-Content -LiteralPath $marked -Stream 'Zone.Identifier' -Value "[ZoneTransfer]`r`nZoneId=3"
  $hadMark = $null -ne (Get-Item -LiteralPath $marked -Stream 'Zone.Identifier' -ErrorAction SilentlyContinue)
  Unblock-Programs $markedDir # the other program is not there, which is no error
  Check ($hadMark -and $null -eq (Get-Item -LiteralPath $marked -Stream 'Zone.Identifier' -ErrorAction SilentlyContinue)) 'the mark of a downloaded file is taken off the programs'

  # --- masamong writes UTF-8: a Korean folder name arrives whole on a console with code page 949 ---
  $koreanFolder = 'C:\Users\' + [char]0xD64D + [char]0xAE38 + [char]0xB3D9 + '\AppData\Roaming\Masamong'
  $speaker = Join-Path $tmp 'speaks-utf8.cmd'
  [IO.File]::WriteAllText((Join-Path $tmp 'speaks-utf8.json'), (@{ output = @{ data_root = $koreanFolder } } | ConvertTo-Json -Compress), (New-Object System.Text.UTF8Encoding($false)))
  Set-Content -LiteralPath $speaker -Value '@type "%~dp0speaks-utf8.json"' -Encoding ASCII
  $consoleBefore = $null
  try {
    $consoleBefore = [Console]::OutputEncoding
    [Console]::OutputEncoding = [Text.Encoding]::GetEncoding(949)
  } catch { Write-Host "skip the code page of the console cannot be changed here ($($_.Exception.Message))"; $consoleBefore = $null }
  if ($null -ne $consoleBefore) {
    try {
      $spoken = ''
      try { $spoken = ((Invoke-Masamong $speaker @('status') | Out-String).Trim() | ConvertFrom-Json).output.data_root } catch { Write-Host $_.Exception.Message }
      Check ($spoken -ceq $koreanFolder) 'a Korean folder name is read whole although the console uses code page 949'
      Check ([Console]::OutputEncoding.CodePage -eq 949) 'the code page of the console is put back after the call'
      try { $null = Invoke-Masamong 'cmd.exe' @('/c', 'exit 3') } catch { }
      Check ([Console]::OutputEncoding.CodePage -eq 949) 'the code page of the console is put back after a call that failed'
    } finally { [Console]::OutputEncoding = $consoleBefore }
  }

  # --- WIN-10: instances are found by the --data-root of their processes ---
  $found = Get-InstanceRoots @(
    [pscustomobject]@{ CommandLine = '"C:\p\masamongd.exe" --supervise --data-root "D:\bots\one two" --web' },
    [pscustomobject]@{ CommandLine = 'C:\p\masamong.exe --data-root=E:\bots\three tray' },
    [pscustomobject]@{ CommandLine = 'C:\p\masamongd.exe --web' })
  Check ($found -contains 'D:\bots\one two') 'a quoted --data-root is read'
  Check (($found | Where-Object { $_ -like 'E:\bots\three*' }).Count -eq 1) 'a --data-root=<path> is read'
  Check ($found.Count -le 3) 'the default root is listed once with the others'

  # --- an installation that was cut off does not block the next one ---
  # Each case: what is on the disk (the content of a program is its version, 'broken' does not start), and the two
  # programs that the next run goes on with. '!' stands for a file that is not there.
  $realInvoke = (Get-Item Function:\Invoke-Masamong).ScriptBlock
  $goodManifest = '{"version":1,"files":["masamong.exe","masamongd.exe"]}'
  $cutOff = @(
    @{ Case = 'while the new files are staged'; Want = 'v1 v1'; Files = @{ 'masamong.exe' = 'v1'; 'masamongd.exe' = 'v1'; 'masamong.exe.new' = 'v2'; 'masamongd.exe.new' = 'half' } },
    @{ Case = 'with the first program set aside'; Want = 'v1 v1'; Files = @{ 'masamong.exe.old' = 'v1'; 'masamongd.exe' = 'v1'; 'masamong.exe.new' = 'v2'; 'masamongd.exe.new' = 'v2' } },
    @{ Case = 'between the two programs'; Want = 'v1 v1'; Files = @{ 'masamong.exe' = 'v2'; 'masamong.exe.old' = 'v1'; 'masamongd.exe' = 'v1'; 'masamongd.exe.new' = 'v2' } },
    @{ Case = 'with the second program set aside'; Want = 'v1 v1'; Files = @{ 'masamong.exe' = 'v2'; 'masamong.exe.old' = 'v1'; 'masamongd.exe.old' = 'v1'; 'masamongd.exe.new' = 'v2' } },
    @{ Case = 'after both programs, with a notice set aside'; Want = 'v2 v2'; Files = @{ 'masamong.exe' = 'v2'; 'masamong.exe.old' = 'v1'; 'masamongd.exe' = 'v2'; 'masamongd.exe.old' = 'v1'; 'LICENSE.old' = 'text'; 'LICENSE.new' = 'text' } },
    @{ Case = 'after both programs, and the new ones do not start'; Want = 'v1 v1'; Files = @{ 'masamong.exe' = 'broken'; 'masamong.exe.old' = 'v1'; 'masamongd.exe' = 'v2'; 'masamongd.exe.old' = 'v1' } },
    @{ Case = 'with the manifest set aside'; Want = 'v2 v2'; Files = @{ 'masamong.exe' = 'v2'; 'masamong.exe.old' = 'v1'; 'masamongd.exe' = 'v2'; 'masamongd.exe.old' = 'v1'; '.masamong-manifest.json.old' = $goodManifest; '.masamong-manifest.json.new' = '{"vers' } },
    @{ Case = 'with a manifest that was not written to its end'; Want = 'v2 v2'; Files = @{ 'masamong.exe' = 'v2'; 'masamongd.exe' = 'v2'; '.masamong-manifest.json' = ''; '.masamong-manifest.json.old' = $goodManifest } },
    @{ Case = 'while the old files are deleted'; Want = 'v2 v2'; Files = @{ 'masamong.exe' = 'v2'; 'masamongd.exe' = 'v2'; 'masamongd.exe.old' = 'v1'; '.masamong-manifest.json' = $goodManifest; '.masamong-manifest.json.old' = $goodManifest } },
    @{ Case = 'while it was undone'; Want = 'v1 v1'; Files = @{ 'masamong.exe' = 'v1'; 'masamongd.exe' = 'v2'; 'masamongd.exe.old' = 'v1' } },
    @{ Case = 'between the two programs of a first installation'; Want = 'v2 !'; Files = @{ 'masamong.exe' = 'v2'; 'masamongd.exe.new' = 'v2' } })
  try {
    Set-Item Function:\Invoke-Masamong -Value {
      param([string]$Exe, [string[]]$Arguments)
      $said = (Get-Content -LiteralPath $Exe -Raw).Trim()
      if ($said -eq 'broken') { throw 'it does not start' }
      return '{"output":{"version":"' + $said + '"}}'
    }
    $installFiles = @($script:KnownInstallFiles)
    foreach ($cut in $cutOff) {
      $cutDir = Join-Path $tmp ('cut-' + [guid]::NewGuid().ToString('N'))
      New-Item -ItemType Directory -Path $cutDir | Out-Null
      foreach ($file in $cut.Files.Keys) { Set-Content -LiteralPath (Join-Path $cutDir $file) -Value $cut.Files[$file] }
      $said = ''
      $repairs = @()
      try {
        Assert-InstallDirectory $cutDir
        $repairs = @((Repair-InterruptedInstall $cutDir $installFiles $tmp), (Repair-InterruptedInstall $cutDir $installFiles $tmp))
        Assert-NoInstallRecoveryFiles $cutDir $installFiles
      } catch { $said = $_.Exception.Message }
      $pair = (@(foreach ($file in $script:ProgramNames) {
        $path = Join-Path $cutDir $file
        if (Test-Path -LiteralPath $path) { (Get-Content -LiteralPath $path -Raw).Trim() } else { '!' }
      }) -join ' ')
      $lost = @($cut.Files.Keys | Where-Object { $_ -like '*.old' -and -not (Test-Path -LiteralPath (Join-Path $cutDir ($_ -replace '\.old$', ''))) })
      Check ($said -eq '' -and $pair -eq $cut.Want -and $lost.Count -eq 0) "cut off $($cut.Case): the next run goes on with '$pair' ($said)"
      Check (($repairs -join ' ') -eq 'True False') "cut off $($cut.Case): the next run knows that there was something to put in order, and the one after it that there is nothing"
      if ($cut.Files.ContainsKey('.masamong-manifest.json.old')) { Check ($null -ne (Read-InstallManifest $cutDir)) "cut off $($cut.Case): the manifest is whole again" }
    }

    # a file that a program holds: nothing can be put in order, and the person is told what helps
    $heldDir = Join-Path $tmp 'cut-held'
    New-Item -ItemType Directory -Path $heldDir | Out-Null
    foreach ($held in @(@{ File = 'masamong.exe.old'; Pair = 'v2' }, @{ File = 'masamong.exe'; Pair = 'broken' }, @{ File = 'masamongd.exe.new'; Pair = 'v2' })) {
      foreach ($file in @('masamong.exe', 'masamongd.exe', 'masamong.exe.old', $held.File)) { Set-Content -LiteralPath (Join-Path $heldDir $file) -Value $held.Pair }
      $holder = [IO.File]::Open((Join-Path $heldDir $held.File), [IO.FileMode]::Open, [IO.FileAccess]::Read, [IO.FileShare]::Read)
      $heldMessage = ''
      try { $null = Repair-InterruptedInstall $heldDir $installFiles $tmp } catch { $heldMessage = $_.Exception.Message } finally { $holder.Close() }
      Check ($heldMessage.Contains("the file $(Join-Path $heldDir $held.File) is still in use") -and $heldMessage -match 'or restart the computer, then run the same line again' -and $heldMessage -notmatch 'delete') "a leftover that a program holds is named with what helps ($heldMessage)"
    }
  } finally { Set-Item Function:\Invoke-Masamong -Value $realInvoke }

  # --- one installation or removal at a time, in every window of the computer ---
  $lockDir = Join-Path $tmp 'locked'
  New-Item -ItemType Directory -Path $lockDir | Out-Null
  Set-Content -LiteralPath (Join-Path $lockDir 'masamongd.exe.new') -Value 'x'
  function Invoke-Removal {
    $ErrorActionPreference = 'Continue'
    return (& powershell -NoProfile -ExecutionPolicy Bypass -File (Join-Path $root 'install.ps1') -Uninstall -Prefix $lockDir 2>&1 | Out-String -Width 400)
  }
  Check ((Get-InstallLockName) -like 'Global\*') "the lock is one for every session of the computer ($(Get-InstallLockName))"
  $lock = Enter-InstallLock
  try { $said = Invoke-Removal } finally { Exit-InstallLock $lock }
  Check ($null -ne $lock -and (Test-Said $said 'installed or removed in another window') -and (Test-Path -LiteralPath (Join-Path $lockDir 'masamongd.exe.new'))) "a removal takes nothing while an installation runs in another window ($said)"
  $said = Invoke-Removal
  Check ($said -match 'Removed Masamong from' -and -not (Test-Path -LiteralPath $lockDir)) "after that the removal goes through ($said)"
  $realLockName = (Get-Item Function:\Get-InstallLockName).ScriptBlock
  Set-Item Function:\Get-InstallLockName -Value { throw 'no such thing here' }
  $lock = Enter-InstallLock
  Exit-InstallLock $lock
  Check ($null -eq $lock) 'where Windows gives no lock, an installation goes on without one'
  Set-Item Function:\Get-InstallLockName -Value { throw (New-Object UnauthorizedAccessException 'denied') }
  $said = ''
  try { Exit-InstallLock (Enter-InstallLock) } catch { $said = $_.Exception.Message }
  Check ($said -match 'in another window') "a lock that may not be opened is one in use ($said)"
  Set-Item Function:\Get-InstallLockName -Value $realLockName
  if ($PSVersionTable.PSVersion.Major -gt 5) { Write-Host 'skip the lock of another account: only Windows PowerShell 5.1 makes one here' } else {
    $everyone = New-Object Security.Principal.SecurityIdentifier('S-1-1-0')
    $closed = New-Object Security.AccessControl.MutexSecurity
    $closed.AddAccessRule((New-Object Security.AccessControl.MutexAccessRule($everyone, 'FullControl', 'Deny')))
    $created = $false
    $others = New-Object System.Threading.Mutex($false, (Get-InstallLockName), [ref]$created, $closed)
    try { $said = Invoke-Removal } finally { $others.Dispose() }
    Check ($created -and (Test-Said $said 'installed or removed in another window')) "a removal waits for the installation of another account ($said)"
  }

  # --- whose folder it is: only our own names, or MASAMONG_FORCE for the piped script ---
  $foreignDir = Join-Path $tmp 'foreign-install'
  New-Item -ItemType Directory -Path $foreignDir | Out-Null
  foreach ($file in @('masamong.exe', 'notes.txt')) { Set-Content -LiteralPath (Join-Path $foreignDir $file) -Value 'x' }
  $foreignMessage = ''
  try { Assert-InstallDirectory $foreignDir } catch { $foreignMessage = $_.Exception.Message }
  Check ($foreignMessage -match '-Force' -and $foreignMessage.Contains("`$env:MASAMONG_FORCE = '1'")) "a folder with other files is refused, and both ways to use it are named ($foreignMessage)"
  $env:MASAMONG_FORCE = '1'
  $forced = $true
  try { Assert-InstallDirectory $foreignDir } catch { $forced = $false }
  Remove-Item Env:MASAMONG_FORCE
  Check $forced 'MASAMONG_FORCE=1 allows a folder with other files'
  Remove-Item -LiteralPath (Join-Path $foreignDir 'notes.txt')
  New-Item -ItemType Directory -Path (Join-Path $foreignDir 'LICENSE') | Out-Null
  $foreignMessage = ''
  try { Assert-InstallDirectory $foreignDir } catch { $foreignMessage = $_.Exception.Message }
  Check ($foreignMessage -match '-Force') 'a folder of the same name as one of our files is not ours'
  Remove-Item -LiteralPath (Join-Path $foreignDir 'LICENSE')
  foreach ($file in @('masamongd.exe.new', 'LICENSE.old')) { Set-Content -LiteralPath (Join-Path $foreignDir $file) -Value 'x' }
  $owned = $true
  try { Assert-InstallDirectory $foreignDir } catch { $owned = $false }
  Check $owned 'a folder with nothing but our own files is ours without a manifest'
  foreach ($case in @(
    @{ Files = @('LICENSE', 'LICENSE.old'); Ours = $false }, @{ Files = @('THIRD_PARTY_NOTICES.md.new'); Ours = $false },
    @{ Files = @(); Ours = $true }, @{ Files = @('LICENSE', 'masamong.ico.old'); Ours = $true }, @{ Files = @('masamongd.exe.new'); Ours = $true },
    @{ Files = @($script:WriteTestName); Ours = $true }, @{ Files = @('LICENSE', ($script:ManifestName + '.new')); Ours = $true })) {
    $namedDir = Join-Path $tmp ('names-' + [guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $namedDir | Out-Null
    foreach ($file in $case.Files) { Set-Content -LiteralPath (Join-Path $namedDir $file) -Value 'x' }
    $owned = $true
    try { Assert-InstallDirectory $namedDir } catch { $owned = $false }
    Check ($owned -eq $case.Ours) "a folder with '$($case.Files -join ', ')' is $(if ($case.Ours) { '' } else { 'not ' })ours"
  }
  # an update that adds a file was cut off before it wrote its manifest
  Set-Content -LiteralPath (Join-Path $foreignDir $script:ManifestName) -Value $goodManifest
  Set-Content -LiteralPath (Join-Path $foreignDir 'masamong.ico.new') -Value 'x'
  Set-Content -LiteralPath (Join-Path $foreignDir $script:WriteTestName) -Value 'x'
  $null = Remove-ManagedFiles $foreignDir
  Check (-not (Test-Path -LiteralPath $foreignDir)) 'a removal takes what an interrupted installation left with it'

  # --- the end of an installation: the setup page opens where somebody sees it ---
  $endDir = Join-Path $tmp "it's installed"
  New-Item -ItemType Directory -Path $endDir | Out-Null
  Check (Test-FirstInstall $endDir) 'a folder without the program is a first installation'
  Set-Content -LiteralPath (Join-Path $endDir 'masamong.exe.old') -Value 'x'
  Check (-not (Test-FirstInstall $endDir)) 'a program that an interrupted update set aside is no first installation'
  Set-Content -LiteralPath (Join-Path $endDir 'masamong.exe') -Value 'x'
  Remove-Item -LiteralPath (Join-Path $endDir 'masamong.exe.old')
  Check (-not (Test-FirstInstall $endDir)) 'an installed program is no first installation'
  $realRedirected = (Get-Item Function:\Test-OutputRedirected).ScriptBlock
  $realInStartMenu = (Get-Item Function:\Test-InStartMenu).ScriptBlock
  $endSettings = @{ SSH_CONNECTION = $env:SSH_CONNECTION; MASAMONG_NO_BROWSER = $env:MASAMONG_NO_BROWSER }
  $asked = Join-Path $endDir 'asked.txt'
  $endings = @(
    @{ Case = 'a first installation in a window'; Opens = $true; First = $true },
    @{ Case = 'a first installation by the piped line'; Opens = $true; First = $true; Piped = $true },
    @{ Case = 'an update'; First = $false },
    @{ Case = 'an update by the piped line'; First = $false; Piped = $true },
    @{ Case = 'an update without an entry in the Start menu'; First = $false; NoEntry = $true },
    @{ Case = 'a first installation whose output a program reads'; First = $true; Redirected = $true },
    @{ Case = 'a first installation by the piped line whose output a program reads'; First = $true; Redirected = $true; Piped = $true; Short = $true },
    @{ Case = 'a first installation over SSH'; First = $true; Variable = 'SSH_CONNECTION' },
    @{ Case = 'a first installation with MASAMONG_NO_BROWSER'; First = $true; Variable = 'MASAMONG_NO_BROWSER' },
    @{ Case = 'a first installation with -NoOpen'; First = $true; NoOpen = $true })
  try {
    foreach ($name in $endSettings.Keys) { Set-Item "Env:$name" '' }
    foreach ($end in $endings) {
      $program = New-FakeProgram $endDir 0
      Remove-Item -LiteralPath $asked -ErrorAction SilentlyContinue
      $script:installTestRedirected = [bool]$end.Redirected
      Set-Item Function:\Test-OutputRedirected -Value { return $script:installTestRedirected }
      $script:installTestInStartMenu = -not [bool]$end.NoEntry
      Set-Item Function:\Test-InStartMenu -Value { return $script:installTestInStartMenu }
      if ($end.Variable) { Set-Item "Env:$($end.Variable)" '1' }
      $said = @(Show-NextStep $program ([bool]$end.First) ([bool]$end.NoOpen) ([bool]$end.Piped) 3>&1 6>&1 | ForEach-Object { "$_" }) -join "`n"
      if ($end.Variable) { Set-Item "Env:$($end.Variable)" '' }
      if ($end.Opens) {
        $line = if (Test-Path -LiteralPath $asked) { (Get-Content -LiteralPath $asked -Raw).Trim() } else { '' }
        Check ($line -like 'open in *' -and (Test-SamePath $line.Substring(8) $endDir) -and $said -match 'setup page opens in your browser now' -and $said -notmatch 'Next:') "$($end.Case) opens the setup page ($line)"
      } else {
        $long = $said.Contains("& '" + $program.Replace("'", "''") + "' open")
        $way = if ($end.Short) { $said -match '(?m)^  masamong open$' } else { $long }
        Check (-not (Test-Path -LiteralPath $asked) -and $said -match 'Next:' -and $way -and $long -ne [bool]$end.Short) "$($end.Case) opens nothing and names the command"
        Check (($said -match 'Open Masamong from the Start menu') -eq (-not $end.Short -and -not $end.NoEntry)) "$($end.Case) names the Start menu where Masamong is in it"
      }
    }
    $said = @(Show-NextStep $program $false $false $true $true 3>&1 6>&1 | ForEach-Object { "$_" }) -join "`n"
    Check ($said -match 'The bot may be off, .* To start it:' -and $said -notmatch 'Next:' -and $said.Contains("& '" + $program.Replace("'", "''") + "' open")) 'after an interrupted update a person hears that the bot may be off and how to start it'
    $script:installTestRedirected = $false
    $program = New-FakeProgram $endDir 1
    $said = @(Show-NextStep $program $true $false $false 3>&1 6>&1 | ForEach-Object { "$_" }) -join "`n"
    Check ($said -match 'did not open \(exit code 1\)' -and $said.Contains("& '" + $program.Replace("'", "''") + "' open")) 'a setup page that does not open is a warning with the command'
    Remove-Item -LiteralPath $program
    $said = @(Show-NextStep $program $true $false $false 3>&1 6>&1 | ForEach-Object { "$_" }) -join "`n"
    Check ($said -match 'the setup page did not open') 'a program that is gone at the end is a warning too'
  } finally {
    Set-Item Function:\Test-OutputRedirected -Value $realRedirected
    Set-Item Function:\Test-InStartMenu -Value $realInStartMenu
    foreach ($name in $endSettings.Keys) { Set-Item "Env:$name" "$($endSettings[$name])" }
  }

  # --- the entry in the Start menu belongs to one installation ---
  Check ((Test-ShortcutWanted '' 'C:\Apps\Masamong' $false) -and (Test-ShortcutWanted 'c:\apps\masamong\' 'C:\Apps\Masamong' $false)) 'an installation in a folder of its own takes a free entry, or keeps its own'
  Check (-not (Test-ShortcutWanted 'C:\Other\Masamong' 'C:\Apps\Masamong' $false)) 'an installation in a folder of its own leaves the entry of another one alone'
  Check (Test-ShortcutWanted 'C:\Other\Masamong' 'C:\Apps\Masamong' $true) 'the installation in the usual folder has the entry'

  # --- a removal names the data folder and the saved keys ---
  $keyTargets = 'masamong/home/openrouter masamong/home-1a2b/discord.token'
  $englishKeys = @('', 'Currently stored credentials for masamong/*:', '', '    Target: LegacyGeneric:target=masamong/home/openrouter', '    Type: Generic ',
    '    User: masamong', '    Local machine persistence', '    ', '    Target: masamong/home-1a2b/discord.token', '    Type: Generic ')
  Check ((@(Read-CredentialTargets $englishKeys) -join ' ') -ceq $keyTargets) 'the saved keys are read from an English cmdkey'
  $koreanWords = @(([string][char]0xB300 + [char]0xC0C1), ([string][char]0xC885 + [char]0xB958)) # target, type
  $koreanKeys = @('', ('masamong/*' + [char]0xC5D0 + ' :'), '', "    $($koreanWords[0]): LegacyGeneric:target=masamong/home/openrouter", "    $($koreanWords[1]): Generic ",
    "    $($koreanWords[0]): masamong/home-1a2b/discord.token  ")
  Check ((@(Read-CredentialTargets $koreanKeys) -join ' ') -ceq $keyTargets) 'the saved keys are read from a Korean cmdkey'
  Check (@(Read-CredentialTargets @('', 'Currently stored credentials for masamong/*:', '', '* NONE *', 'credentials: masamong/*')).Count -eq 0) 'without saved keys none is read'
  $script:installTestKeys = $keyTargets.Split(' ')
  Set-Item 'Function:\cmdkey.exe' -Value {
    param([string]$Question)
    if ($Question -like '/list:*') { return @($script:installTestKeys | ForEach-Object { "    Target: LegacyGeneric:target=$_" }) }
    if ($Question -notlike '*discord.token') { $script:installTestKeys = @($script:installTestKeys | Where-Object { "/delete:$_" -ne $Question }) }
    return 'CMDKEY: some words'
  }
  $script:installTestKeys = @($script:installTestKeys) + 'masamong/home/exa'
  $left = @(Remove-MasamongCredentials (Get-MasamongCredentials))
  Check (($left -join ' ') -eq 'masamong/home-1a2b/discord.token' -and (@(Get-MasamongCredentials) -join ' ') -eq ($left -join ' ')) "a key that Windows does not delete is not counted as deleted ($($left -join ', '))"
  $script:installTestKeys = @('masamong/home/exa')
  Check (@(Remove-MasamongCredentials (Get-MasamongCredentials)).Count -eq 0) 'keys that are deleted leave nothing to name'
  Remove-Item -LiteralPath 'Function:\cmdkey.exe'
  Check ((Get-RemoveKeysHint $true).Contains('& ([scriptblock]::Create((irm https://raw.githubusercontent.com/kim0040/masamong2/main/install.ps1))) -Uninstall -RemoveKeys') -and
         (Get-RemoveKeysHint $false).Contains('run this again with -Uninstall -RemoveKeys')) 'the hint about saved keys names a line that works without a file'
  $namedCli = Join-Path $tmp 'names-its-folder.exe'
  Set-Content -LiteralPath $namedCli -Value 'x'
  $env:MASAMONG_DATA_ROOT = Join-Path $tmp 'default data'
  try {
    Set-Item Function:\Invoke-Masamong -Value { param([string]$Exe, [string[]]$Arguments) return '{"output":{"running":false,"data_root":"D:\\bot data"}}' }
    Check ((Get-DataFolder $namedCli) -ceq 'D:\bot data') 'the data folder that the program names is the one that is kept'
    Set-Item Function:\Invoke-Masamong -Value { param([string]$Exe, [string[]]$Arguments) throw 'it does not start' }
    Check ((Get-DataFolder $namedCli) -eq (Join-Path $tmp 'default data')) 'a program that does not answer leaves the default data folder'
    Check ((Get-DataFolder (Join-Path $tmp 'missing.exe')) -eq (Join-Path $tmp 'default data')) 'without a program the default data folder is named'
  } finally {
    Set-Item Function:\Invoke-Masamong -Value $realInvoke
    Remove-Item Env:MASAMONG_DATA_ROOT
  }

  # --- WIN-9: the script parses when it is piped into iex ---
  $env:MASAMONG_INSTALL_LIBRARY = '1'
  $piped = $true
  try { Get-Content -LiteralPath (Join-Path $root 'install.ps1') -Raw | Invoke-Expression } catch { $piped = $false; Write-Host $_.Exception.Message }
  Remove-Item Env:MASAMONG_INSTALL_LIBRARY
  Check $piped 'install.ps1 loads through iex (no script path needed)'

  # --- the piped line in a window with Set-StrictMode: a download that fails is named, and the lock is free again ---
  $libraryMark = '# Used by tests: load the functions above and stop.'
  $pipedText = Get-Content -LiteralPath (Join-Path $root 'install.ps1') -Raw
  $pipedFile = Join-Path $tmp 'piped.txt'
  $pipedChild = Join-Path $tmp 'piped-child.ps1'
  Set-Content -LiteralPath $pipedFile -Value $pipedText.Replace($libraryMark, "function Get-ReleaseBinaries { throw 'no network here' }`n" + $libraryMark) -Encoding ASCII
  Set-Content -LiteralPath $pipedChild -Encoding ASCII -Value @'
param($PipedFile, $LockName)
Set-StrictMode -Version Latest
try { Get-Content -LiteralPath $PipedFile -Raw | Invoke-Expression } catch { "it ends with: $($_.Exception.Message)" }
# another thread, because a thread gets a lock that it holds a second time
"the lock is free: $([powershell]::Create().AddScript('param($n) (New-Object System.Threading.Mutex($false, $n)).WaitOne(0)').AddArgument($LockName).Invoke())"
'@
  $localBefore = $env:LOCALAPPDATA
  $env:LOCALAPPDATA = Join-Path $tmp 'piped-local'
  $ErrorActionPreference = 'Continue'
  try {
    $said = & powershell -NoProfile -ExecutionPolicy Bypass -File $pipedChild $pipedFile (Get-InstallLockName) 2>&1 | Out-String -Width 400
    Check ($said -match 'it ends with: no network here' -and $said -match 'the lock is free: True') "a download that fails is what a person hears, also with Set-StrictMode, and the lock is let go of ($said)"

    # --- a computer that runs only approved scripts ---
    $said = & powershell -NoProfile -ExecutionPolicy Bypass -Command "`$ExecutionContext.SessionState.LanguageMode = 'ConstrainedLanguage'; Get-Content -LiteralPath '$pipedFile' -Raw | Invoke-Expression" 2>&1 | Out-String -Width 400
    Check ((Test-Said $said 'only approved scripts on this computer') -and $said -notmatch 'no network here' -and -not (Test-Path -LiteralPath $env:LOCALAPPDATA)) "where PowerShell runs only approved scripts the first line says so ($said)"

    # --- a download that fails touches nothing in the folder ---
    $foreignNew = Join-Path $env:LOCALAPPDATA 'Programs\Masamong\LICENSE.new'
    New-Item -ItemType Directory -Path (Split-Path -Parent $foreignNew) | Out-Null
    Set-Content -LiteralPath $foreignNew -Value 'of somebody else'
    $env:MASAMONG_FORCE = '1'
    $said = & powershell -NoProfile -ExecutionPolicy Bypass -File $pipedChild $pipedFile (Get-InstallLockName) 2>&1 | Out-String -Width 400
    Check ($said -match 'it ends with: no network here' -and (Test-Path -LiteralPath $foreignNew)) "a download that fails leaves the files in the folder alone ($said)"
  } finally {
    $ErrorActionPreference = 'Stop'
    $env:LOCALAPPDATA = $localBefore
    Remove-Item Env:MASAMONG_FORCE -ErrorAction SilentlyContinue
  }

  # --- the whole script with programs that only answer: install, repair what was cut off, remove ---
  if ($PSVersionTable.PSVersion.Major -gt 5) { Write-Host 'skip the whole script: only Windows PowerShell 5.1 builds the programs for it' } else {
    $package = Join-Path $tmp 'unpacked zip'
    New-Item -ItemType Directory -Path $package | Out-Null
    Add-Type -OutputType ConsoleApplication -OutputAssembly (Join-Path $package 'masamong.exe') -TypeDefinition @'
using System;
using System.IO;
using System.Text;
static class Program {
  static int Main(string[] args) {
    File.AppendAllText(Environment.GetEnvironmentVariable("MASAMONG_TEST_LOG"), string.Join(" ", args) + "\n");
    string root = (Environment.GetEnvironmentVariable("MASAMONG_DATA_ROOT") ?? "").Replace("\\", "\\\\");
    byte[] answer = new UTF8Encoding(false).GetBytes("{\"ok\":true,\"output\":{\"version\":\"9.9.9\",\"running\":false,\"starting\":false,\"data_root\":\"" + root + "\"}}\n");
    using (Stream stdout = Console.OpenStandardOutput()) { stdout.Write(answer, 0, answer.Length); }
    return 0;
  }
}
'@
    Copy-Item -LiteralPath (Join-Path $package 'masamong.exe') -Destination (Join-Path $package 'masamongd.exe')
    Copy-Item -LiteralPath (Join-Path $root 'install.ps1'), (Join-Path $root 'LICENSE') -Destination $package
    Copy-Item -LiteralPath (Join-Path $root 'assets\brand\app\app-icon.ico') -Destination (Join-Path $package 'masamong.ico')
    $wholeBefore = @{}
    foreach ($name in @('APPDATA', 'LOCALAPPDATA', 'MASAMONG_DATA_ROOT', 'MASAMONG_TEST_LOG')) { $wholeBefore[$name] = [Environment]::GetEnvironmentVariable($name) }
    function Invoke-WholeScript([string[]]$Switches, [switch]$Strict) {
      $ErrorActionPreference = 'Continue'
      $script = Join-Path $package 'install.ps1'
      $text = if ($Strict) { & powershell -NoProfile -ExecutionPolicy Bypass -Command "Set-StrictMode -Version Latest; & '$script' $Switches" 2>&1 | Out-String -Width 400 }
      else { & powershell -NoProfile -ExecutionPolicy Bypass -File $script @Switches 2>&1 | Out-String -Width 400 }
      return [pscustomobject]@{ Code = $LASTEXITCODE; Text = $text }
    }
    try {
      $env:APPDATA = Join-Path $tmp 'whole\appdata'
      $env:LOCALAPPDATA = Join-Path $tmp 'whole\localappdata'
      $env:MASAMONG_DATA_ROOT = Join-Path $tmp ('whole\' + [char]0xD64D + [char]0xAE38 + [char]0xB3D9)
      $env:MASAMONG_TEST_LOG = Join-Path $tmp 'whole\asked.txt'
      New-Item -ItemType Directory -Force -Path $env:APPDATA, $env:LOCALAPPDATA, $env:MASAMONG_DATA_ROOT | Out-Null
      $installed = Join-Path $env:LOCALAPPDATA 'Programs\Masamong'
      $wholeNames = 'LICENSE masamong.exe masamong.ico masamongd.exe'
      function Get-WholeNames { return (@(Get-ChildItem -LiteralPath $installed -Force | Where-Object { $_.Name -ne $script:ManifestName } | Sort-Object Name | ForEach-Object { $_.Name }) -join ' ') }

      $run = Invoke-WholeScript @()
      Check ($run.Code -eq 0 -and (Get-WholeNames) -eq $wholeNames -and @(Read-InstallManifest $installed) -contains 'masamong.ico') "a first installation from the unpacked ZIP ($(Get-WholeNames); $($run.Text))"
      Check ($run.Text -match 'Next:' -and @(Get-Content -LiteralPath $env:MASAMONG_TEST_LOG) -notcontains 'open') 'the setup page is not opened where a program reads the output'
      Check (Test-SamePath (Get-ShortcutFolder (Get-StartMenuPath)) $installed) 'the first installation is in the Start menu'
      Check (Has-PathEntry (Get-UserPath).Value $installed) 'the first installation is in the user PATH'

      # an update that was cut off between the two programs
      Rename-Item -LiteralPath (Join-Path $installed 'masamong.exe') -NewName 'masamong.exe.old'
      Rename-Item -LiteralPath (Join-Path $installed $script:ManifestName) -NewName ($script:ManifestName + '.old')
      Set-Content -LiteralPath (Join-Path $installed 'masamongd.exe.new') -Value 'half'
      $run = Invoke-WholeScript @() -Strict
      Check ($run.Code -eq 0 -and (Get-WholeNames) -eq $wholeNames -and $null -ne (Read-InstallManifest $installed)) "the next run after an interrupted one installs ($(Get-WholeNames); $($run.Text))"
      Check ($run.Text -match 'The bot may be off') 'the next run after an interrupted one says that the bot may be off'

      Set-Content -LiteralPath (Join-Path $env:MASAMONG_DATA_ROOT 'config.yaml') -Value 'x'
      $run = Invoke-WholeScript @('-Uninstall') -Strict
      Check ($run.Code -eq 0 -and -not (Test-Path -LiteralPath $installed) -and -not (Test-Path -LiteralPath (Get-StartMenuPath)) -and -not (Has-PathEntry (Get-UserPath).Value $installed)) "a removal takes the programs, the Start menu entry and the PATH entry ($($run.Text))"
      Check ($run.Text -match 'Your data folder was kept: ' -and $run.Text -match 'Your backups are inside it' -and (Test-Path -LiteralPath (Join-Path $env:MASAMONG_DATA_ROOT 'config.yaml'))) 'a removal keeps the data folder and says where it is'
      $asks = @(Get-Content -LiteralPath $env:MASAMONG_TEST_LOG -Encoding UTF8)
      Check (@($asks | Where-Object { $_ -like "*--data-root $(Normalize-PathEntry $env:MASAMONG_DATA_ROOT) autostart off" }).Count -eq 1) 'a data folder with a Korean name is handed back to the program as it is'
    } finally {
      foreach ($name in $wholeBefore.Keys) { Set-Item "Env:$name" "$($wholeBefore[$name])" }
    }
  }

  # --- WIN-11: start-test.ps1 -Reset deletes only a folder the script made ---
  $docs = Join-Path $tmp 'Documents'
  New-Item -ItemType Directory -Path $docs | Out-Null
  Set-Content -LiteralPath (Join-Path $docs 'thesis.txt') -Value 'precious'
  $env:MASAMONG_TRY_ROOT = $docs
  $ErrorActionPreference = 'Continue'
  $resetOut = & powershell -NoProfile -ExecutionPolicy Bypass -File (Join-Path $root 'start-test.ps1') -Reset 2>&1 | Out-String
  $ErrorActionPreference = 'Stop'
  Check ((Test-Path (Join-Path $docs 'thesis.txt')) -and $resetOut -match 'not created by this script') '-Reset refuses a folder without the marker and leaves it alone'
} finally {
  $env:Path = $processPathBefore
  Remove-Item Env:MASAMONG_TRY_ROOT -ErrorAction SilentlyContinue
  Remove-Item Env:MASAMONG_INSTALL_ENV_KEY -ErrorAction SilentlyContinue
  [Microsoft.Win32.Registry]::CurrentUser.DeleteSubKeyTree($scratchKey, $false)
  Remove-Item -LiteralPath $tmp -Recurse -Force -ErrorAction SilentlyContinue
}
if ($realEnvKey) { $realEnvKey.Close() }
$verifyReal = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $false)
$realUserPathAfter = $null
$realUserPathKindAfter = [Microsoft.Win32.RegistryValueKind]::ExpandString
if ($null -ne $verifyReal) {
  try {
    $realUserPathAfter = $verifyReal.GetValue('Path', $null, [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
    if ($null -ne $realUserPathAfter) { $realUserPathKindAfter = $verifyReal.GetValueKind('Path') }
  } finally { $verifyReal.Close() }
}
Check ($realUserPathAfter -ceq $realUserPathBefore -and $realUserPathKindAfter -eq $realUserPathKindBefore) 'the real user PATH value and registry type are restored exactly'
if ($failures -gt 0) { Write-Host "$failures check(s) failed"; exit 1 }
Write-Host 'all install checks passed'
