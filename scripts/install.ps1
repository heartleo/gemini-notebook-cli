<#
Install gemini-notebook-cli from a GitHub release on Windows.

  irm https://raw.githubusercontent.com/heartleo/gemini-notebook-cli/main/scripts/install.ps1 | iex

Environment variables:
  GEMINI_NOTEBOOK_CLI_VERSION         release tag, default: latest
  GEMINI_NOTEBOOK_CLI_INSTALL_DIR     install directory,
                                      default: %LOCALAPPDATA%\Programs\gemini-notebook-cli
  GEMINI_NOTEBOOK_CLI_NO_PATH_UPDATE  set to 1 to leave the user PATH alone
  GEMINI_NOTEBOOK_CLI_BASE_URL        releases URL, default: the GitHub releases of the project

The binary is checked against the SHA256SUMS.txt of the same release before it
is installed. All work happens in a function called on the last line, so a
download that is cut short runs nothing. The script never calls exit, because
that would close the shell it was piped into.
#>

function Install-GeminiNotebookCli {
    Set-StrictMode -Version Latest
    $ErrorActionPreference = 'Stop'
    $ProgressPreference = 'SilentlyContinue'

    $repo = 'heartleo/gemini-notebook-cli'
    $name = 'gemini-notebook-cli'

    $version = if ($env:GEMINI_NOTEBOOK_CLI_VERSION) { $env:GEMINI_NOTEBOOK_CLI_VERSION } else { 'latest' }
    $dir = if ($env:GEMINI_NOTEBOOK_CLI_INSTALL_DIR) { $env:GEMINI_NOTEBOOK_CLI_INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA "Programs\$name" }
    $base = if ($env:GEMINI_NOTEBOOK_CLI_BASE_URL) { $env:GEMINI_NOTEBOOK_CLI_BASE_URL } else { "https://github.com/$repo/releases" }
    $base = $base.TrimEnd('/')

    # HTTPS only; plain HTTP is accepted for a loopback test server. The part before
    # the first / ? or # is the authority: it may not carry user information (an @),
    # or "http://localhost:80@host" would name host, not localhost.
    if ($base -notmatch '^https://[^/?#@]+([/?#]|$)' -and $base -notmatch '^http://(127\.0\.0\.1|localhost|\[::1\])(:[0-9]+)?([/?#]|$)') {
        throw "install: GEMINI_NOTEBOOK_CLI_BASE_URL must be an https URL (http only for a loopback server): $base"
    }
    if ($version -ne 'latest') {
        if ($version -notmatch '^v?\d+\.\d+\.\d+([-+][0-9A-Za-z.+-]+)?$') { throw "install: invalid version: $version" }
        if (-not $version.StartsWith('v')) { $version = "v$version" }
    }

    # Windows PowerShell 5.1 does not enable TLS 1.2 by default.
    [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

    $processor = if ($env:PROCESSOR_ARCHITEW6432) { $env:PROCESSOR_ARCHITEW6432 } else { $env:PROCESSOR_ARCHITECTURE }
    switch ($processor) {
        'AMD64' { }
        'ARM64' { Write-Host 'ARM64 Windows runs the amd64 build through emulation.' }
        default { throw "install: unsupported architecture: $processor" }
    }
    $asset = "$name-windows-amd64.exe"
    $url = if ($version -eq 'latest') { "$base/latest/download" } else { "$base/download/$version" }

    $tmp = Join-Path ([IO.Path]::GetTempPath()) ("$name-install-" + [guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $tmp | Out-Null
    try {
        # The binary and SHA256SUMS.txt are two requests. For "latest" a release
        # published between them pairs the files of two releases, so one mismatch
        # starts over; a pinned version cannot change, and a second mismatch fails.
        $attempts = if ($version -eq 'latest') { 2 } else { 1 }
        for ($attempt = 1; $true; $attempt++) {
            Write-Host "Downloading $asset ($version)"
            foreach ($file in @($asset, 'SHA256SUMS.txt')) {
                try {
                    Invoke-WebRequest -Uri "$url/$file" -OutFile (Join-Path $tmp $file) -UseBasicParsing
                } catch {
                    throw "install: download failed: $url/$file ($($_.Exception.Message))"
                }
            }

            $want = $null
            foreach ($line in Get-Content -LiteralPath (Join-Path $tmp 'SHA256SUMS.txt')) {
                if ($line -match '^([0-9a-fA-F]{64})\s+\*?(\S.*?)\s*$' -and $Matches[2] -eq $asset) {
                    $want = $Matches[1].ToLowerInvariant()
                    break
                }
            }
            if (-not $want) { throw "install: no checksum for $asset in SHA256SUMS.txt" }
            # Hash with .NET, not Get-FileHash: that is a module function, and it was not
            # found when Windows PowerShell was started from PowerShell 7.
            $stream = [System.IO.File]::OpenRead((Join-Path $tmp $asset))
            try {
                $sha = [System.Security.Cryptography.SHA256]::Create()
                try { $got = ([BitConverter]::ToString($sha.ComputeHash($stream)) -replace '-', '').ToLowerInvariant() } finally { $sha.Dispose() }
            } finally { $stream.Dispose() }
            if ($got -eq $want) { break }
            if ($attempt -ge $attempts) { throw "install: checksum mismatch for ${asset}: expected $want, got $got" }
            Write-Host 'Checksum mismatch; the latest release may have changed during the download. Trying once more.'
        }
        Write-Host 'Checksum verified'

        New-Item -ItemType Directory -Force -Path $dir | Out-Null
        $dir = (Resolve-Path -LiteralPath $dir).Path
        $target = Join-Path $dir "$name.exe"
        $stage = Join-Path $dir ".$name.$PID.tmp"
        try {
            Copy-Item -LiteralPath (Join-Path $tmp $asset) -Destination $stage -Force
            Move-Item -LiteralPath $stage -Destination $target -Force
        } catch {
            Remove-Item -LiteralPath $stage -Force -ErrorAction SilentlyContinue
            throw "install: cannot replace $target; close any running $name and try again ($($_.Exception.Message))"
        }

        $out = & $target --version 2>&1
        if ($LASTEXITCODE -eq 0) { Write-Host "Installed: $out" } else { Write-Warning "$target was installed but did not run: $out" }

        if ($env:GEMINI_NOTEBOOK_CLI_NO_PATH_UPDATE -ne '1') {
            $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
            $entries = @()
            if ($userPath) { $entries = @($userPath -split ';' | Where-Object { $_ }) }
            $present = @($entries | Where-Object { $_.TrimEnd('\') -ieq $dir.TrimEnd('\') })
            if ($present.Count -eq 0) {
                [Environment]::SetEnvironmentVariable('Path', (($entries + $dir) -join ';'), 'User')
                Write-Host "Added $dir to your user PATH. Open a new terminal to use it everywhere."
            }
        }
        # This session's PATH is separate from the saved one: a terminal opened before
        # an earlier install lacks the directory although the saved PATH has it.
        $session = @($env:Path -split ';' | Where-Object { $_ -and $_.TrimEnd('\') -ieq $dir.TrimEnd('\') })
        if ($session.Count -eq 0) { $env:Path = "$env:Path;$dir" }
        Write-Host "Run $name --help, then sign in as described in the Quick start of the README."
    } finally {
        Remove-Item -LiteralPath $tmp -Recurse -Force -ErrorAction SilentlyContinue
    }
}

Install-GeminiNotebookCli
