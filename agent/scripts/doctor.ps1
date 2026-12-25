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
        if ($env:USERPROFILE -and $env:USERPROFILE.Length -gt 1) { $s = $s -ireplace [regex]::Escape($env:USERPROFILE), '~' }
        return $s
    }

    # the same for foxsync's own JSON, where a backslash is written twice; it holds no command lines
    function Hide-FoxJson([string]$s) {
        $s = $s -creplace 'fs[rad]_[A-Za-z0-9_-]+', '<token>'
        $s = $s -creplace 'fsrk1[a-z0-9-]+', '<recovery-key>'
        $h = $env:USERPROFILE
        if ($h -and $h.Length -gt 1) {
            foreach ($form in @($h.Replace('\', '\\'), $h.Replace('\', '/'), $h)) { $s = $s -ireplace [regex]::Escape($form), '~' }
        }
        return $s
    }

    # Runs a program and reads what it writes as UTF-8 (foxsync writes UTF-8; the console's code page garbles names).
    # Not through the pipeline: PowerShell kills a program whose output it captures that way when the script is stopped
    # (Ctrl-C), and foxsync must be allowed to finish the sign-in it has started. Nothing here ever kills it.
    function Invoke-FoxNative([string]$exe, [string]$arguments) {
        $info = New-Object System.Diagnostics.ProcessStartInfo
        $info.FileName = $exe
        $info.Arguments = $arguments
        $info.UseShellExecute = $false
        $info.RedirectStandardOutput = $true
        $info.RedirectStandardError = $true
        $info.StandardOutputEncoding = New-Object System.Text.UTF8Encoding $false
        $info.StandardErrorEncoding = New-Object System.Text.UTF8Encoding $false
        $res = @{ Code = -1; Out = ''; Err = ''; TimedOut = $false }
        try {
            $p = [System.Diagnostics.Process]::Start($info)
            $out = $p.StandardOutput.ReadToEndAsync()
            $err = $p.StandardError.ReadToEndAsync()
            $clock = [System.Diagnostics.Stopwatch]::StartNew()
            while (-not $p.HasExited) {
                if ($clock.Elapsed.TotalSeconds -gt 180) { $res.TimedOut = $true; return $res }
                Start-Sleep -Milliseconds 100
            }
            $p.WaitForExit()
            $res.Code = $p.ExitCode
            $res.Out = [string]$out.Result
            $res.Err = [string]$err.Result
        } catch { $res.Err = [string]$_.Exception.Message }
        return $res
    }

    function Get-FoxVersion([string]$exe) {
        $line = ((Invoke-FoxNative $exe 'version').Out -split "`n")[0].Trim()
        if ($line) { return $line }
        return 'version unknown'
    }

    function Get-FoxNumber([string]$line) {
        if ($line -match '[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?') { return $Matches[0] }
        return ''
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
    $daemons = @()
    $unreadable = 0
    $session = (Get-Process -Id $PID).SessionId
    if (Get-Command Get-CimInstance -ErrorAction SilentlyContinue) {
        try {
            $procs = @(Get-CimInstance -ClassName Win32_Process -ErrorAction Stop | Where-Object { $_.Name -like 'foxsync*' -and ($null -eq $_.SessionId -or $_.SessionId -eq $session) })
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
            if (-not $cl) { $unreadable++ }
            $role = 'command'
            if ($cl -match '\sdaemon(\s|$)') { $role = 'background sync'; $nd++; $daemons += [string]$pr.ExecutablePath }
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
    $switchedOff = $false
    $taskRuns = @()
    if (Get-Command Get-ScheduledTask -ErrorAction SilentlyContinue) {
        # each account has its own task; "foxsync" is the old shared name, listed only when it is this account's
        $sid = ''
        try { $sid = [System.Security.Principal.WindowsIdentity]::GetCurrent().User.Value } catch { }
        $taskName = 'foxsync'
        $t = $null
        if ($sid) {
            try { $t = Get-ScheduledTask -TaskName ('foxsync-' + $sid) -ErrorAction Stop; $taskName = 'foxsync-' + $sid } catch { }
        }
        if (-not $t) {
            try {
                $old = Get-ScheduledTask -TaskName 'foxsync' -ErrorAction Stop
                $who = [string]$old.Principal.UserId
                if (-not $who -or @($sid, $env:USERNAME, "$env:USERDOMAIN\$env:USERNAME") -contains $who) { $t = $old }
            } catch { }
        }
        if ($t) {
            Write-FoxLine ('  scheduled task "' + $taskName + '": ' + $t.State)
            foreach ($a in $t.Actions) {
                Write-FoxLine ('      runs: ' + (Hide-FoxSecret (([string]$a.Execute + ' ' + [string]$a.Arguments).Trim())))
                if ($a.Execute) { $taskRuns += ([string]$a.Execute).Trim('"') }
            }
            if ([string]$t.State -eq 'Disabled') { $switchedOff = $true } else { $starts++ }
        }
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
    if ($switchedOff) {
        Write-FoxLine ('  WARN  the scheduled task "' + $taskName + '" is disabled, so the background sync does not start with it. To fix: foxsync install-service')
        Add-FoxLevel 1
    } elseif ($starts -eq 0) {
        Write-FoxLine '  nothing found that starts foxsync; the check below says whether that is what you want.'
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
        $ran = Invoke-FoxNative $first 'doctor --json'
        $raw = $ran.Out.Replace("`r`n", "`n")
        $rc = $ran.Code
        $parsed = $null
        if ($rc -ge 0 -and $rc -le 2 -and $raw.TrimStart().StartsWith('{')) { try { $parsed = $raw | ConvertFrom-Json } catch { $parsed = $null } }
        if ($null -eq $parsed) {
            $said = [string](((($ran.Err + $ran.Out) -split "`n") | Where-Object { $_ -notlike 'Comparing *' }) | Select-Object -First 1)
            $said = $said.Trim()
            if ($said -match 'unknown command') {
                Write-FoxLine '  FAIL  this foxsync program cannot run the check. It is too old to know "foxsync doctor".'
                Write-FoxLine '        To fix: run: foxsync update   (or install the newest version with the installer)'
            } elseif ($ran.TimedOut) {
                Write-FoxLine '  FAIL  foxsync doctor did not finish within 3 minutes. It was left running.'
            } else {
                Write-FoxLine ('  FAIL  foxsync doctor stopped without a result (exit status ' + $rc + ').')
            }
            if ($said) { Write-FoxLine ('        It said: ' + (Hide-FoxSecret $said)) }
            Add-FoxLevel 2
        } else {
            $json = Hide-FoxJson $raw
            # what only Windows can tell: whether the background sync runs, and which program it is
            $byId = @{}
            foreach ($r in $parsed.results) { $byId[[string]$r.id] = $r }
            $seenRunning = $haveCim -and $nd -gt 0
            $results = @($parsed.results | Where-Object { -not ($seenRunning -and $_.id -eq 'install.background_sync' -and $_.unchecked) })
            $unch = @{}
            $order = New-Object System.Collections.Generic.List[string]
            foreach ($r in $results) {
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
            if ($seenRunning) {
                if ($byId['install.background_sync'] -and $byId['install.background_sync'].unchecked) {
                    Write-FoxLine '  PASS The background sync is running (seen in the list of running programs).'
                }
                $mine = [string][System.IO.Path]::GetDirectoryName($first)
                $places = @($daemons | Where-Object { $_ }) + @($taskRuns)
                $others = @($places | ForEach-Object { [string][System.IO.Path]::GetDirectoryName($_) } | Where-Object { $_ -and $_ -ine $mine } | Sort-Object -Unique)
                foreach ($dir in $others) {
                    $mineNo = Get-FoxNumber (Get-FoxVersion $first)
                    $theirs = Join-Path $dir (Split-Path -Leaf $first)
                    $theirNo = ''
                    if (Test-Path -LiteralPath $theirs) { $theirNo = Get-FoxNumber (Get-FoxVersion $theirs) }
                    if ($theirNo -and $theirNo -ne $mineNo) {
                        Write-FoxLine ('  FAIL the background sync or its scheduled task runs version ' + $theirNo + ' from ' + (Hide-FoxSecret $dir) + ', not version ' + $mineNo + ' from ' + (Hide-FoxSecret $mine) + '.')
                        Add-FoxLevel 2
                    } else {
                        Write-FoxLine ('  WARN the background sync or its scheduled task runs a program in ' + (Hide-FoxSecret $dir) + ', not the one in ' + (Hide-FoxSecret $mine) + '.')
                        Add-FoxLevel 1
                    }
                }
            } elseif ($haveCim -and $byId['install.background_sync'].unchecked -and $byId['server.enrolled'].status -eq 'PASS' -and $byId['server.paused'].status -eq 'PASS') {
                if ($unreadable -gt 0) {
                    Write-FoxLine '  WARN could not read what the running foxsync programs were started with, so whether the background sync runs is not known.'
                    Add-FoxLevel 1
                } else {
                    Write-FoxLine '  FAIL the background sync is not running, so nothing syncs by itself.'
                    Write-FoxLine '       To fix: open the foxsync app, or log out and in.'
                    Add-FoxLevel 2
                }
            }
            $pass = @($results | Where-Object { $_.status -eq 'PASS' }).Count
            $warn = @($results | Where-Object { $_.status -eq 'WARN' }).Count
            $fail = @($results | Where-Object { $_.status -eq 'FAIL' }).Count
            Write-FoxLine ''
            Write-FoxLine ('  {0} passed, {1} warning(s), {2} failed.' -f $pass, $warn, $fail)
            if ($fail -gt 0) { Add-FoxLevel 2 } elseif ($warn -gt 0) { Add-FoxLevel 1 }
        }
    }
    if ($null -eq $json -and $starts -eq 0 -and -not $switchedOff) {
        Write-FoxLine '  WARN  nothing starts foxsync when you log in. To fix: foxsync install-service'
        Add-FoxLevel 1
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
