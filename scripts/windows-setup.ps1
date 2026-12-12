# Muster's setup on Windows, run as an administrator: by the join command, or by Muster
# itself with the administrator credentials you gave it. It turns on OpenSSH Server (part
# of Windows), adds a local "muster" account whose key can only run the read-only report,
# and lets the Console log in as the account that ran this with a five-minute certificate.
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$pub = '{{PUB}}'
$ca = '{{CA}}'
$consoleUser = '{{CONSOLE_USER}}'
$report = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('{{REPORT_B64}}'))

$id = [Security.Principal.WindowsIdentity]::GetCurrent()
if (-not (New-Object Security.Principal.WindowsPrincipal $id).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
  throw 'Run this in an administrator PowerShell.'
}
if (-not $consoleUser) { $consoleUser = $env:USERNAME }

# OpenSSH Server: Windows 10 1809, Server 2019 and later carry it as an optional feature
if (-not (Get-Service sshd -ErrorAction SilentlyContinue)) {
  Write-Output 'Turning on OpenSSH Server (this can take a few minutes)...'
  Add-WindowsCapability -Online -Name OpenSSH.Server~~~~0.0.1.0 | Out-Null
}
Set-Service sshd -StartupType Automatic
Start-Service sshd
if (-not (Get-NetFirewallRule -Name 'OpenSSH-Server-In-TCP' -ErrorAction SilentlyContinue)) {
  New-NetFirewallRule -Name 'OpenSSH-Server-In-TCP' -DisplayName 'OpenSSH Server (sshd)' -Enabled True -Direction Inbound -Protocol TCP -Action Allow -LocalPort 22 | Out-Null
}

# the muster account: a random password nobody knows, hidden from the sign-in screen
if (-not (Get-LocalUser muster -ErrorAction SilentlyContinue)) {
  $chars = [char[]]'abcdefghijkmnopqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789'
  $pw = -join (1..28 | ForEach-Object { $chars | Get-Random }) + '#7a'
  New-LocalUser -Name muster -Password (ConvertTo-SecureString $pw -AsPlainText -Force) -PasswordNeverExpires -UserMayNotChangePassword -Description 'Muster read-only report' | Out-Null
}
$hide = 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Winlogon\SpecialAccounts\UserList'
New-Item $hide -Force | Out-Null
New-ItemProperty $hide -Name muster -Value 0 -PropertyType DWord -Force | Out-Null

# files sshd reads must be writable only by SYSTEM and Administrators
function Lock($path, $readers) {
  $a = @($path, '/inheritance:r', '/grant', '*S-1-5-18:F', '/grant', '*S-1-5-32-544:F')
  foreach ($r in $readers) { $a += @('/grant', "${r}:R") }
  icacls @a | Out-Null
}
$dir = Join-Path $env:ProgramData 'Muster'
New-Item -ItemType Directory -Force $dir | Out-Null
Set-Content -Path "$dir\muster-report.ps1" -Value $report -Encoding UTF8
Set-Content -Path "$dir\authorized_keys" -Value $pub -Encoding ASCII
Lock "$dir\muster-report.ps1" @('muster')
Lock "$dir\authorized_keys" @('muster')

$ssh = Join-Path $env:ProgramData 'ssh'
Set-Content -Path "$ssh\muster_ca.pub" -Value $ca -Encoding ASCII
Lock "$ssh\muster_ca.pub" @()
New-Item -ItemType Directory -Force "$ssh\muster_principals" | Out-Null
Set-Content -Path "$ssh\muster_principals\$consoleUser" -Value $consoleUser -Encoding ASCII
Lock "$ssh\muster_principals\$consoleUser" @()

# sshd_config: the Console lines before any Match block, the muster account's own block at the end
$cfg = "$ssh\sshd_config"
Copy-Item $cfg "$cfg.before-muster" -Force
$text = Get-Content $cfg -Raw
$text = [regex]::Replace($text, '(?s)# muster begin.*?# muster end\r?\n', '')
$text = [regex]::Replace($text, '(?s)\r?\n# muster match begin.*?# muster match end\r?\n?', '')
$top = "# muster begin`r`nTrustedUserCAKeys __PROGRAMDATA__/ssh/muster_ca.pub`r`nAuthorizedPrincipalsFile __PROGRAMDATA__/ssh/muster_principals/%u`r`n# muster end`r`n"
$bottom = "`r`n# muster match begin`r`nMatch User muster`r`n    AuthorizedKeysFile __PROGRAMDATA__/Muster/authorized_keys`r`n    ForceCommand powershell.exe -NoProfile -NonInteractive -ExecutionPolicy Bypass -File C:/ProgramData/Muster/muster-report.ps1`r`n# muster match end`r`n"
Set-Content -Path $cfg -Value ($top + $text.TrimEnd() + $bottom) -Encoding ASCII
& "$env:windir\System32\OpenSSH\sshd.exe" -t 2>&1 | Out-Null
if ($LASTEXITCODE -ne 0) {
  Copy-Item "$cfg.before-muster" $cfg -Force
  throw 'sshd did not accept the new settings, so they were put back.'
}
$hostKey = Get-Content "$ssh\ssh_host_ed25519_key.pub" -ErrorAction SilentlyContinue
Write-Output "MUSTER_HOSTNAME=$env:COMPUTERNAME"
Write-Output "MUSTER_CONSOLE_ON=$consoleUser"
Write-Output "MUSTER_HOSTKEY=$hostKey"
Write-Output 'Muster is set up on this computer.'
# restart sshd a moment later, from a separate process: when Muster runs this over SSH,
# restarting it here would cut off the session before Muster reads the lines above
Start-Process -WindowStyle Hidden powershell.exe -ArgumentList '-NoProfile', '-Command', 'Start-Sleep 3; Restart-Service sshd'
