# foxsync doctor for Windows: is foxsync on this computer syncing correctly?
#
#   irm https://<your foxsync server>/doctor.ps1 | iex        or        powershell -ExecutionPolicy Bypass -File doctor.ps1
#
# It looks at what the foxsync program itself cannot see (every copy of foxsync on PATH, the running foxsync programs and
# what they were started with, what starts them when you log in, which browsers are installed), then runs
# "foxsync doctor --json" and prints a readable summary. Everything goes into one report file whose path is printed at
# the end: paste its contents when you ask for help. No profile contents, tokens or keys are in it; secrets on command
# lines are hidden.
#
# READ-ONLY, apart from that report file. Windows PowerShell 5.1 and PowerShell 7. In "irm | iex" the window stays open:
# the exit status is left in $LASTEXITCODE (and $global:FoxDoctorExit) and nothing calls "exit". When it runs as a file
# the exit status is the process exit status: 0 everything fine, 1 warnings only, 2 something is wrong.

function Invoke-FoxsyncDoctor {
    $ErrorActionPreference = 'Continue'
    $script:FoxWorst = 0
    $script:FoxReport = New-Object System.Collections.Generic.List[string]

    function Add-FoxLevel([int]$n) { if ($n -gt $script:FoxWorst) { $script:FoxWorst = $n } }
    function Write-FoxLine([string]$text) { Write-Host $text; $script:FoxReport.Add($text) }
    function Write-FoxHead([string]$text) { Write-FoxLine ''; Write-FoxLine ('== ' + $text + ' ==') }

    # hide secrets and the user folder in text that comes from command lines
    function Hide-FoxSecret([string]$s) {
        if ($null -eq $s) { return '' }
        $s = $s -creplace 'fs[rad]_[A-Za-z0-9_-]+', '<token>'
        $s = $s -creplace 'fsrk1[a-z0-9-]+', '<recovery-key>'
        $s = $s -replace '(--(recovery-key|token|code|user-code|device-code|password|key)[= ])\S+', '$1<hidden>'
        $s = $s -creplace '(FOXSYNC_RECOVERY_KEY=)\S+', '$1<hidden>'
        $s = $s -creplace '[A-HJKMNP-Z2-9]{4}-[A-HJKMNP-Z2-9]{4}', '<code>'
        if ($env:USERPROFILE) { $s = $s.Replace($env:USERPROFILE, '~') }
        return $s
    }

    function Get-FoxVersion([string]$exe) {
        try {
            $o = & $exe version 2>$null | Select-Object -First 1
            if ($o) { return [string]$o }
        } catch { }
        return 'version unknown'
    }

    Write-FoxLine ('foxsync doctor, field check (' + [System.Environment]::OSVersion.VersionString + ')')
    Write-FoxLine ('date: ' + (Get-Date).ToString('yyyy-MM-dd HH:mm:ss'))

    # ---- 1. every foxsync on PATH ----
    Write-FoxHead '1. foxsync programs on this computer'
    $found = @()
    $seen = @{}
    foreach ($c in @(Get-Command foxsync -All -CommandType Application -ErrorAction SilentlyContinue)) {
        $p = $c.Source
        if (-not $p) { continue }
        $real = $p
        try { $real = (Get-Item -LiteralPath $p -ErrorAction Stop).FullName } catch { }
        if ($seen.ContainsKey($real.ToLowerInvariant())) { continue }
        $seen[$real.ToLowerInvariant()] = $true
        $found += $real
        Write-FoxLine ('  ' + (Hide-FoxSecret $real) + '  ->  ' + (Hide-FoxSecret (Get-FoxVersion $real)))
    }
    $first = $null
    if ($found.Count -gt 0) { $first = $found[0] }
    if ($found.Count -eq 0) {
        Write-FoxLine '  FAIL  foxsync is not on your PATH (or not installed).'
        Write-FoxLine '        To fix: install it with the installer from your foxsync server, or add its folder to PATH.'
        Add-FoxLevel 2
    } elseif ($found.Count -gt 1) {
        Write-FoxLine ('  WARN  ' + $found.Count + ' copies of foxsync are on your PATH. Keep one and remove the others; the background sync may run another copy than the one you type.')
        Add-FoxLevel 1
    } else {
        Write-FoxLine '  PASS  one copy of foxsync is on your PATH.'
    }

    # ---- 2. running foxsync programs ----
    Write-FoxHead '2. foxsync programs that are running'
    $procs = @()
    $haveCim = $false
    if (Get-Command Get-CimInstance -ErrorAction SilentlyContinue) {
        try {
            $procs = @(Get-CimInstance -ClassName Win32_Process -ErrorAction Stop | Where-Object { $_.Name -like 'foxsync*' })
            $haveCim = $true
        } catch { }
    }
    if (-not $haveCim) {
        Write-FoxLine '  (the list of running programs is not available here)'
    } else {
        $nd = 0; $nt = 0
        foreach ($pr in $procs) {
            $cl = [string]$pr.CommandLine
            if ($cl -match '\sdoctor(\s|$)') { continue }
            $role = 'command'
            if ($cl -match '\sdaemon(\s|$)') { $role = 'background sync'; $nd++ }
            elseif ($cl -match '\stray(\s|$)') { $role = 'status icon (tray)'; $nt++ }
            elseif ($cl -match '\s(ui|gui)(\s|$)') { $role = 'control page (GUI server)' }
            Write-FoxLine ('  ' + $role + '  (process ' + $pr.ProcessId + ')')
            Write-FoxLine ('      program: ' + (Hide-FoxSecret ([string]$pr.ExecutablePath)))
            Write-FoxLine ('      started as: ' + (Hide-FoxSecret $cl))
        }
        if (($procs | Measure-Object).Count -eq 0) { Write-FoxLine '  no foxsync program is running.' }
        if ($nd -gt 1 -or $nt -gt 1) {
            Write-FoxLine '  WARN  more than one background sync or status icon is running. Log out and in, or end the extra ones in Task Manager.'
            Add-FoxLevel 1
        }
    }

    # ---- 3. what starts foxsync when you log in ----
    Write-FoxHead '3. what starts foxsync when you log in'
    $starts = 0
    if (Get-Command Get-ScheduledTask -ErrorAction SilentlyContinue) {
        try {
            $t = Get-ScheduledTask -TaskName 'foxsync' -ErrorAction Stop
            $starts++
            Write-FoxLine ('  scheduled task "foxsync": ' + $t.State)
            foreach ($a in $t.Actions) { Write-FoxLine ('      runs: ' + (Hide-FoxSecret (([string]$a.Execute + ' ' + [string]$a.Arguments).Trim()))) }
        } catch { }
    }
    try {
        $run = Get-ItemProperty -Path 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Run' -ErrorAction Stop
        foreach ($prop in $run.PSObject.Properties) {
            if ($prop.Name -like 'foxsync*') {
                $starts++
                Write-FoxLine ('  startup entry "' + $prop.Name + '": ' + (Hide-FoxSecret ([string]$prop.Value)))
            }
        }
    } catch { }
    if ($starts -eq 0) {
        Write-FoxLine '  WARN  nothing starts foxsync when you log in. To fix: foxsync install-service'
        Add-FoxLevel 1
    }

    # ---- 4. browsers ----
    Write-FoxHead '4. installed browsers'
    $pf = $env:ProgramFiles; $pf86 = ${env:ProgramFiles(x86)}; $la = $env:LOCALAPPDATA
    $cands = @(
        @('Firefox', "$pf\Mozilla Firefox\firefox.exe"), @('Firefox', "$pf86\Mozilla Firefox\firefox.exe"),
        @('Waterfox', "$pf\Waterfox\waterfox.exe"), @('Waterfox', "$la\Waterfox\waterfox.exe"),
        @('Chrome', "$pf\Google\Chrome\Application\chrome.exe"), @('Chrome', "$pf86\Google\Chrome\Application\chrome.exe"),
        @('Edge', "$pf86\Microsoft\Edge\Application\msedge.exe"), @('Edge', "$pf\Microsoft\Edge\Application\msedge.exe"),
        @('Brave', "$pf\BraveSoftware\Brave-Browser\Application\brave.exe"), @('Vivaldi', "$la\Vivaldi\Application\vivaldi.exe"),
        @('Chromium', "$la\Chromium\Application\chrome.exe")
    )
    $nb = 0
    foreach ($c in $cands) {
        if ($c[1] -and (Test-Path -LiteralPath $c[1])) {
            $nb++
            $v = ''
            try { $v = (Get-Item -LiteralPath $c[1]).VersionInfo.ProductVersion } catch { }
            Write-FoxLine ('  ' + $c[0] + ': ' + (Hide-FoxSecret $c[1]) + '  ->  ' + $(if ($v) { $v } else { 'version unknown' }))
        }
    }
    if ($nb -eq 0) { Write-FoxLine '  (no browser found in the usual places)' }

    # ---- 5. foxsync doctor ----
    Write-FoxHead '5. foxsync doctor'
    $json = $null
    if (-not $first) {
        Write-FoxLine '  skipped: there is no foxsync program to ask.'
    } else {
        $raw = ''
        $rc = 2
        try {
            $lines = & $first doctor --json 2>$null
            $rc = $LASTEXITCODE
            $raw = ($lines | ForEach-Object { [string]$_ }) -join "`n"
        } catch { $raw = '' }
        $parsed = $null
        if ($raw.TrimStart().StartsWith('{')) { try { $parsed = $raw | ConvertFrom-Json } catch { $parsed = $null } }
        if ($null -eq $parsed) {
            Write-FoxLine '  FAIL  this foxsync program cannot run the check. It is probably too old to know "foxsync doctor".'
            $said = ''
            try { $said = (& $first doctor 2>&1 | Select-Object -First 1 | ForEach-Object { [string]$_ }) } catch { }
            Write-FoxLine ('        It said: ' + (Hide-FoxSecret $said))
            Write-FoxLine '        To fix: run: foxsync update   (or install the newest version with the installer)'
            Add-FoxLevel 2
        } else {
            $json = $raw
            $unch = @{}
            $order = New-Object System.Collections.Generic.List[string]
            foreach ($r in $parsed.results) {
                if ($r.unchecked) {
                    if (-not $unch.ContainsKey($r.message)) { $unch[$r.message] = New-Object System.Collections.Generic.List[string]; $order.Add($r.message) }
                    $unch[$r.message].Add([string]$r.id)
                    continue
                }
                $subject = ''
                if ($r.subject) { $subject = [string]$r.subject + ': ' }
                Write-FoxLine ('  {0,-4} {1}{2}' -f $r.status, (Hide-FoxSecret $subject), (Hide-FoxSecret ([string]$r.message)))
                if ($r.status -ne 'PASS') {
                    if ($r.fix) { Write-FoxLine ('       To fix: ' + (Hide-FoxSecret ([string]$r.fix))) }
                    Write-FoxLine ('       (' + $r.id + ')')
                }
            }
            foreach ($m in $order) {
                $why = $m -replace '^Could not be checked: ', ''
                Write-FoxLine ('  WARN {0} check(s) could not run: {1}' -f $unch[$m].Count, $why)
                Write-FoxLine ('       (' + ($unch[$m] -join ', ') + ')')
                Write-FoxLine '       To fix: Fix the problem above, then run foxsync doctor again.'
            }
            Write-FoxLine ''
            Write-FoxLine ('  {0} passed, {1} warning(s), {2} failed.' -f $parsed.summary.pass, $parsed.summary.warn, $parsed.summary.fail)
            if ($rc -ge 0 -and $rc -le 2) { Add-FoxLevel $rc } else { Add-FoxLevel 2 }
        }
    }

    Write-FoxHead 'Result'
    switch ($script:FoxWorst) {
        0 { Write-FoxLine '  everything is fine (exit status 0)' }
        1 { Write-FoxLine '  needs a look: see the WARN lines above (exit status 1)' }
        default { Write-FoxLine '  something is wrong: see the FAIL lines above (exit status 2)' }
    }

    # the report file: the only thing written
    $dir = $env:TEMP
    if (-not $dir) { $dir = [System.IO.Path]::GetTempPath() }
    $path = Join-Path $dir ('foxsync-doctor-' + (Get-Date).ToString('yyyyMMdd-HHmmss') + '.txt')
    if ($env:FOXSYNC_DOCTOR_REPORT) { $path = $env:FOXSYNC_DOCTOR_REPORT }
    try {
        $body = $script:FoxReport -join "`r`n"
        if ($json) { $body += "`r`n`r`nmachine-readable result (foxsync doctor --json):`r`n" + $json }
        Set-Content -LiteralPath $path -Value $body -Encoding UTF8 -ErrorAction Stop
        Write-Host ''
        Write-Host ('Report file: ' + $path)
        Write-Host '(it holds no profile contents, tokens or keys; paste it when you ask for help)'
    } catch {
        Write-Host ''
        Write-Host 'The report file could not be written; copy the text above instead.'
    }
    return [int]$script:FoxWorst
}

$global:FoxDoctorExit = [int](@(Invoke-FoxsyncDoctor) | Select-Object -Last 1)
$global:LASTEXITCODE = $global:FoxDoctorExit
# "exit" would close the window of someone who ran this with irm | iex: only a script file ends its process
if ($PSCommandPath) { exit $global:FoxDoctorExit }
