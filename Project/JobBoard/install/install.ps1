& {
    $ErrorActionPreference = 'Stop'
    $publicKey = @'
-----BEGIN PUBLIC KEY-----
MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEedA6lvoX/JBHnoPTgFwJHY7D1BsM
PYPpNzGqQQuYDWgc4FNzUGgmLRUeE6a2rctGDOzqg+UCkLH/mr1E7zGieQ==
-----END PUBLIC KEY-----
'@
    $address = 'https://github.com/DevlynZion/Giraffe.JobBoard/releases/latest/download'
    if ($env:JOBBOARD_DOWNLOAD_URL) { $address = $env:JOBBOARD_DOWNLOAD_URL.TrimEnd('/') }

    function Get-ReleaseFile([string] $name) {
        $web = New-Object Net.WebClient
        try {
            $body = $web.DownloadData("$address/$name")
        } catch {
            throw "$name cannot be downloaded: $($_.Exception.GetBaseException().Message)"
        } finally {
            $web.Dispose()
        }
        return , $body
    }

    function Get-Sha256([byte[]] $body) {
        $sha256 = [Security.Cryptography.SHA256]::Create()
        try { return , $sha256.ComputeHash($body) } finally { $sha256.Dispose() }
    }

    function ConvertFrom-DerSignature([byte[]] $der) {
        if ($der.Length -lt 8 -or $der[0] -ne 0x30 -or $der[1] -ne $der.Length - 2) { throw 'not a sequence' }
        $at = 2
        foreach ($part in 1, 2) {
            if ($der[$at] -ne 2) { throw 'not an integer' }
            $end = $at + 1 + $der[$at + 1]
            $at += 2
            while ($at -lt $end -and $der[$at] -eq 0) { $at++ }
            if ($end -ge $der.Length -or $end - $at -ge 32) { throw 'not a P-256 number' }
            @(0) * (31 - $end + $at)
            $der[$at..$end]
            $at = $end + 1
        }
        if ($at -ne $der.Length) { throw 'more than two numbers' }
    }

    function Test-Signature([byte[]] $body, [byte[]] $signature) {
        $spki = [Convert]::FromBase64String(($publicKey -replace '-----[A-Z ]+-----|\s'))
        $blob = [byte[]] ([Text.Encoding]::ASCII.GetBytes('ECS1') + (32, 0, 0, 0) + $spki[27..90])
        $key = [Security.Cryptography.CngKey]::Import($blob, [Security.Cryptography.CngKeyBlobFormat]::EccPublicBlob)
        $ecdsa = New-Object Security.Cryptography.ECDsaCng $key
        try {
            $der = [Convert]::FromBase64String([Text.Encoding]::ASCII.GetString($signature).Trim())
            return $ecdsa.VerifyHash((Get-Sha256 $body), [byte[]] (ConvertFrom-DerSignature $der))
        } catch {
            return $false
        } finally {
            $ecdsa.Dispose()
            $key.Dispose()
        }
    }

    function Get-Program([byte[]] $archive) {
        Add-Type -AssemblyName System.IO.Compression
        $zip = New-Object IO.Compression.ZipArchive (New-Object IO.MemoryStream (, $archive))
        try {
            $entry = $zip.GetEntry('jobboard.exe')
            if (-not $entry -or $entry.Length -eq 0) { throw 'jobboard.exe cannot be unpacked from the archive' }
            $from = $entry.Open()
            $to = New-Object IO.MemoryStream
            try { $from.CopyTo($to) } finally { $from.Dispose() }
            return , $to.ToArray()
        } finally {
            $zip.Dispose()
        }
    }

    function Set-Program([string] $program, [byte[]] $body) {
        $mark = [Guid]::NewGuid().ToString('N').Substring(0, 8)
        $next = "$program.new-$mark"
        $aside = "$program.old-$mark"
        [void] [IO.Directory]::CreateDirectory([IO.Path]::GetDirectoryName($program))
        try {
            [IO.File]::WriteAllBytes($next, $body)
            if (-not [IO.File]::Exists($program)) {
                [IO.File]::Move($next, $program)
                return
            }
            [IO.File]::Move($program, $aside)
            try {
                [IO.File]::Move($next, $program)
            } catch {
                [IO.File]::Move($aside, $program)
                throw
            }
            try { [IO.File]::Delete($aside) } catch { }
        } finally {
            [IO.File]::Delete($next)
        }
    }

    function Test-Listed([string] $path, [string] $folder) {
        foreach ($entry in $path -split ';') {
            if ([Environment]::ExpandEnvironmentVariables($entry).Trim().Trim('"').TrimEnd('\') -eq $folder) { return $true }
        }
        return $false
    }

    function Add-ToPath([string] $folder) {
        $environment = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey('Environment')
        try {
            $path = [string] $environment.GetValue('Path', '', 'DoNotExpandEnvironmentNames')
            if (Test-Listed $path $folder) { return $false }
            $kind = [Microsoft.Win32.RegistryValueKind]::ExpandString
            if ($environment.GetValueNames() -contains 'Path') { $kind = $environment.GetValueKind('Path') }
            $path = $path.TrimEnd(';')
            if ($path) { $path += ';' }
            $environment.SetValue('Path', $path + $folder, $kind)
        } finally {
            $environment.Dispose()
        }
        [Environment]::SetEnvironmentVariable('JOBBOARD_PATH_CHANGED', $null, 'User')
        return $true
    }

    function Install-Program {
        if ([Environment]::OSVersion.Platform -ne 'Win32NT') { throw 'this script is for Windows; use install.sh on macOS and Linux' }
        $machine = 'HKLM:\SYSTEM\CurrentControlSet\Control\Session Manager\Environment'
        $processor = Get-ItemPropertyValue $machine 'PROCESSOR_ARCHITECTURE'
        if ($processor -ne 'AMD64' -and $processor -ne 'ARM64') { throw "there is no jobboard for the processor $processor" }
        $target = 'windows_' + $processor.ToLowerInvariant()
        if ($env:JOBBOARD_HOME) {
            $folder = Join-Path $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($env:JOBBOARD_HOME) 'bin'
        } elseif ($env:LOCALAPPDATA) {
            $folder = Join-Path $env:LOCALAPPDATA 'Programs\jobboard'
        } else {
            throw 'LOCALAPPDATA is not set'
        }

        $sums = Get-ReleaseFile 'SHA256SUMS'
        $signature = Get-ReleaseFile 'SHA256SUMS.sig'
        if (-not (Test-Signature $sums $signature)) {
            throw 'the signature of SHA256SUMS is not valid, so the release cannot be trusted'
        }
        $lines = [Text.Encoding]::ASCII.GetString($sums) -split '\r?\n'
        $named = @($lines -cmatch "^[0-9a-f]{64}  jobboard_[0-9A-Za-z.-]+_$target\.zip$")
        if ($named.Count -ne 1) { throw "SHA256SUMS does not name one archive for $target" }
        $sum, $name = $named[0] -split '  '
        $archive = Get-ReleaseFile $name
        if ([BitConverter]::ToString((Get-Sha256 $archive)).Replace('-', '') -ne $sum) {
            throw "the checksum of $name does not match, so the download is damaged or was changed"
        }
        $body = Get-Program $archive

        $program = Join-Path $folder 'jobboard.exe'
        Set-Program $program $body
        return $folder, $program, $name.Split('_')[1]
    }

    function Install-JobBoard {
        try {
            $folder, $program, $version = Install-Program
        } catch {
            throw "nothing was installed: $($_.Exception.Message)"
        }
        Write-Host "Installed jobboard $version as $program"
        try {
            $added = Add-ToPath $folder
        } catch {
            throw "jobboard is installed, but $folder cannot be added to your PATH; add it yourself: $($_.Exception.Message)"
        }
        if ($added) { Write-Host "Added $folder to your PATH; other terminals see it once you open them again" }
        if (-not (Test-Listed $env:Path $folder)) { $env:Path = $env:Path.TrimEnd(';') + ';' + $folder }
        Write-Host 'Run `jobboard init` inside a repository'
    }

    Install-JobBoard
}
