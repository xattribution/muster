# muster-report.ps1: prints this Windows host's state as one JSON object for Muster.
# Read-only. Installed as C:\ProgramData\Muster\muster-report.ps1; sshd runs it for the
# muster account as a forced command, so Muster's key can run nothing else.
$ErrorActionPreference = 'SilentlyContinue'
$ProgressPreference = 'SilentlyContinue'

function Text($v) { if ($null -eq $v) { '' } else { "$v" } }

$os = Get-CimInstance Win32_OperatingSystem
$cv = Get-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion'
$build = "$($cv.CurrentMajorVersionNumber).$($cv.CurrentMinorVersionNumber).$($cv.CurrentBuildNumber).$($cv.UBR)"
$name = (Text $os.Caption).Trim()
if ($cv.DisplayVersion) { $name = "$name $($cv.DisplayVersion)" }

# a reboot is pending when any of Windows' own markers says so
$reboot = (Test-Path 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\WindowsUpdate\Auto Update\RebootRequired') -or
  (Test-Path 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Component Based Servicing\RebootPending')

# pending updates from the Windows Update Agent; definition updates install themselves, so they are left out
$packages = @()
$searched = 0
try {
  $s = (New-Object -ComObject Microsoft.Update.Session).CreateUpdateSearcher()
  $r = $s.Search("IsInstalled=0 and IsHidden=0 and Type='Software'")
  $searched = [int][double]::Parse((Get-Date -UFormat %s))
  foreach ($u in $r.Updates) {
    $cats = @($u.Categories | ForEach-Object { $_.Name })
    if ($cats -contains 'Definition Updates') { continue }
    $kb = ($u.KBArticleIDs | Select-Object -First 1)
    $title = Text $u.Title
    $packages += [ordered]@{
      name = $(if ($kb) { "KB$kb" } else { $title.Substring(0, [Math]::Min(60, $title.Length)) })
      from = ''
      to = $title
      origin = ($cats -join ', ')
      security = [bool]($u.MsrcSeverity -or ($cats -contains 'Security Updates') -or ($cats -contains 'Critical Updates'))
    }
  }
} catch {}

# automatic updates are on unless policy turns them off
$au = Get-ItemProperty 'HKLM:\SOFTWARE\Policies\Microsoft\Windows\WindowsUpdate\AU'
$unattended = -not ($au -and $au.NoAutoUpdate -eq 1)

$procs = @{}
Get-Process | ForEach-Object { $procs[[int]$_.Id] = $_.ProcessName }
$listening = @()
Get-NetTCPConnection -State Listen | ForEach-Object {
  $a = if ($_.LocalAddress -like '*:*') { "[$($_.LocalAddress)]:$($_.LocalPort)" } else { "$($_.LocalAddress):$($_.LocalPort)" }
  $listening += [ordered]@{ proto = 'tcp'; addr = $a; proc = (Text $procs[[int]$_.OwningProcess]) }
}
Get-NetUDPEndpoint | Where-Object { $_.LocalAddress -ne '127.0.0.1' -and $_.LocalAddress -ne '::1' } | ForEach-Object {
  $a = if ($_.LocalAddress -like '*:*') { "[$($_.LocalAddress)]:$($_.LocalPort)" } else { "$($_.LocalAddress):$($_.LocalPort)" }
  $listening += [ordered]@{ proto = 'udp'; addr = $a; proc = (Text $procs[[int]$_.OwningProcess]) }
}
$listening = @($listening | Sort-Object { "$($_.proto) $($_.addr)" } -Unique)

$users = @(Get-LocalUser | Where-Object { $_.Enabled } | ForEach-Object {
  [ordered]@{ name = $_.Name; uid = 0; keys = '' }
})
$admins = @(Get-LocalGroupMember -SID 'S-1-5-32-544' | ForEach-Object { ($_.Name -split '\\')[-1] }) -join ','

$cpus = [int]$env:NUMBER_OF_PROCESSORS
$pct = (Get-CimInstance Win32_Processor | Measure-Object LoadPercentage -Average).Average
$load = [math]::Round($cpus * $pct / 100, 2)
$memTotal = [int64]$os.TotalVisibleMemorySize
$memFree = [int64]$os.FreePhysicalMemory
$swapTotal = [int64]$os.SizeStoredInPagingFiles
$swapFree = [int64]$os.FreeSpaceInPagingFiles

$disks = @(Get-CimInstance Win32_LogicalDisk -Filter 'DriveType=3 OR DriveType=4' | ForEach-Object {
  $fs = if ($_.DriveType -eq 4) { 'smb' } else { Text $_.FileSystem }
  [ordered]@{ mount = $_.DeviceID; fs = $fs; source = (Text $_.ProviderName); size_kb = [int64]($_.Size / 1024); used_kb = [int64](($_.Size - $_.FreeSpace) / 1024) }
})

$svc = Get-CimInstance Win32_Service
$running = @($svc | Where-Object { $_.State -eq 'Running' }).Count
# an automatic service that stopped with an error, not one that is meant to start on demand
$failed = @($svc | Where-Object { $_.StartMode -eq 'Auto' -and $_.State -ne 'Running' -and $_.ExitCode -ne 0 -and $_.ExitCode -ne 1077 } | ForEach-Object { $_.Name }) -join ','

$containers = @()
if (Get-Command docker -ErrorAction SilentlyContinue) {
  docker ps -a --format '{{.Names}}|{{.Image}}|{{.State}}|{{.Status}}|{{.Ports}}' 2>$null | ForEach-Object {
    $p = $_ -split '\|'
    $containers += [ordered]@{ name = $p[0]; image = $p[1]; state = $p[2]; status = $p[3]; ports = $p[4] }
  }
}

$sessions = @()
quser 2>$null | Select-Object -Skip 1 | ForEach-Object {
  $line = $_.TrimStart('>').Trim()
  $f = $line -split '\s{2,}'
  if ($f.Count -ge 4 -and $f[0] -ne 'muster') {
    $sessions += [ordered]@{ user = $f[0]; tty = $(if ($f.Count -ge 6) { $f[1] } else { 'console' }); since = $f[-1]; from = '' }
  }
}

$gpu = (Get-CimInstance Win32_VideoController | Where-Object { $_.Name -notmatch 'Basic Display|Remote' } | Select-Object -First 1).Name

$report = [ordered]@{
  v = 1
  hostname = $env:COMPUTERNAME
  os = $name
  kernel_running = $build
  kernel_installed = $build
  reboot_required = [bool]$reboot
  lists_mtime = $searched
  unattended = [bool]$unattended
  uptime_s = [int64]((Get-Date) - $os.LastBootUpTime).TotalSeconds
  packages = $packages
  listening = $listening
  users = $users
  admins = $admins
  load = @($load, $load, $load)
  cpus = $cpus
  mem_kb = @($memTotal, $memFree)
  swap_kb = @($swapTotal, $swapFree)
  disks = $disks
  services_running = $running
  services_failed = $failed
  containers = $containers
  sessions = $sessions
  logins = @()
  gpu = (Text $gpu)
}
$report | ConvertTo-Json -Depth 5 -Compress
