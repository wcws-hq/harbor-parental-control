@echo off & set "HARBOR_SELF=%~f0" & "%SystemRoot%\System32\WindowsPowerShell\v1.0\powershell.exe" -NoProfile -ExecutionPolicy Bypass -Command "$m='#HARBOR-'+'POWERSHELL-BEGIN'; $s=[IO.File]::ReadAllText($env:HARBOR_SELF); $t=$s.Substring($s.IndexOf($m)); & ([scriptblock]::Create($t)) $t" & exit /b
#HARBOR-POWERSHELL-BEGIN
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$PayloadText = $args[0]
$Server = '@@SERVER@@'
$Code = '@@CODE@@'
$PublicKey = '@@PUBKEY@@'
@@ARCHIVES@@
$Ed25519Source = @'
@@ED25519_CS@@
'@
$WorkDirSddl = 'O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)'
$TrustedSids = @('S-1-5-18', 'S-1-5-32-544', 'S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464')
$WriteMask = 0x500D0156

function Step($number, $text) {
    Write-Host ''
    Write-Host ('Step ' + $number + ' of 6: ' + $text) -ForegroundColor Cyan
}

function Wait-Close {
    Write-Host ''
    [void](Read-Host 'Press Enter to close this window')
}

function Test-Admin {
    $id = [Security.Principal.WindowsIdentity]::GetCurrent()
    return ([Security.Principal.WindowsPrincipal]$id).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
}

# True when anyone other than SYSTEM and administrators owns the path or may
# change it. Such a file could be swapped while it is being used.
function Test-NonAdminWritable($path) {
    if (Test-Path -LiteralPath $path -PathType Container) {
        $acl = (New-Object IO.DirectoryInfo($path)).GetAccessControl()
    } else {
        $acl = (New-Object IO.FileInfo($path)).GetAccessControl()
    }
    $owner = $acl.GetOwner([Security.Principal.SecurityIdentifier]).Value
    if ($TrustedSids -notcontains $owner) { return $true }
    foreach ($rule in $acl.GetAccessRules($true, $true, [Security.Principal.SecurityIdentifier])) {
        if ($rule.AccessControlType -ne 'Allow') { continue }
        if ($TrustedSids -contains $rule.IdentityReference.Value) { continue }
        if (([int]$rule.FileSystemRights -band $WriteMask) -ne 0) { return $true }
    }
    return $false
}

# Starts this same script again with administrator rights. The text that was
# read from the file once, at the start, goes to a temporary file, and the
# elevated process is told that file's SHA-256 on its own command line. It
# reads the file once, refuses it unless the bytes match, and runs those same
# bytes, so a change to the temporary file or to the downloaded script after
# this point cannot run with administrator rights.
function Start-Elevated($text) {
    $raw = (New-Object Text.UTF8Encoding($false)).GetBytes($text)
    $hash = ([BitConverter]::ToString([Security.Cryptography.SHA256]::Create().ComputeHash($raw)) -replace '-', '').ToLowerInvariant()
    $handoff = [IO.Path]::GetTempFileName()
    [IO.File]::WriteAllBytes($handoff, $raw)
    $quoted = $handoff.Replace("'", "''")
    $loader = '$b=[IO.File]::ReadAllBytes(''' + $quoted + ''');' +
        'try{[IO.File]::Delete(''' + $quoted + ''')}catch{};' +
        '$h=([BitConverter]::ToString([Security.Cryptography.SHA256]::Create().ComputeHash($b)) -replace ''-'','''').ToLowerInvariant();' +
        'if($h -ne ''' + $hash + '''){throw ''The installer was changed before it could start, so it was not run.''};' +
        '$HarborElevatedChild=$true;$t=[Text.Encoding]::UTF8.GetString($b);& ([scriptblock]::Create($t)) $t'
    $encoded = [Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes($loader))
    $powershell = Join-Path ([Environment]::SystemDirectory) 'WindowsPowerShell\v1.0\powershell.exe'
    try {
        Start-Process -FilePath $powershell -ArgumentList @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-EncodedCommand', $encoded) -Verb RunAs -ErrorAction Stop
    } catch {
        [IO.File]::Delete($handoff)
        throw
    }
}

function Get-FileSha256($path) {
    $sha = [Security.Cryptography.SHA256]::Create()
    $stream = [IO.File]::OpenRead($path)
    try {
        return ([BitConverter]::ToString($sha.ComputeHash($stream)) -replace '-', '').ToLowerInvariant()
    } finally {
        $stream.Dispose()
        $sha.Dispose()
    }
}

$work = $null
$exitCode = 1
try {
    Write-Host ''
    Write-Host 'Harbor installer' -ForegroundColor Cyan
    Write-Host 'This sets up Harbor on this computer and links it to your Harbor app.'

    if (-not (Test-Admin)) {
        Write-Host ''
        Write-Host 'Harbor needs permission to install on this computer.'
        Write-Host 'Windows is about to ask you to approve this. Choose Yes.'
        try {
            Start-Elevated $PayloadText
        } catch {
            Write-Host ''
            Write-Host 'The permission prompt was closed or declined, so nothing was installed.'
            Write-Host 'Open this file again and choose Yes when Windows asks.'
            Write-Host $_.Exception.Message
            Wait-Close
            exit 1
        }
        exit 0
    }
    if (-not $HarborElevatedChild) {
        # Someone started this file as administrator directly. The file was read
        # before this check, so it is only safe when no ordinary user can change it.
        $self = $env:HARBOR_SELF
        if (-not $self -or (Test-NonAdminWritable $self) -or (Test-NonAdminWritable (Split-Path -Parent $self))) {
            throw 'This file is in a folder that ordinary users can change, so it will not run as administrator. Close this window, open the file normally (double-click it) and choose Yes when Windows asks.'
        }
    }

    Step 1 'Checking this computer'
    $os = $null
    try { $os = [string][Runtime.InteropServices.RuntimeInformation]::OSArchitecture } catch { }
    if (-not $os) {
        $os = $env:PROCESSOR_ARCHITEW6432
        if (-not $os) { $os = $env:PROCESSOR_ARCHITECTURE }
    }
    switch -Regex ($os) {
        '^(X64|AMD64)$' { $arch = 'amd64' }
        '^ARM64$' { $arch = 'arm64' }
        default { throw ('This Windows computer type (' + $os + ') is not supported by Harbor. Harbor needs 64-bit Windows 10 or 11.') }
    }
    Write-Host ('This is a ' + $arch + ' Windows computer.')
    $archive = $Archives[$arch]
    if (-not $archive) {
        throw ('The Harbor server does not have the installer for ' + $arch + ' Windows computers. Ask whoever runs your Harbor server to add it.')
    }

    Step 2 'Preparing a protected folder'
    $work = Join-Path ([Environment]::GetFolderPath('CommonApplicationData')) ('HarborSetup-' + [Guid]::NewGuid().ToString('N'))
    $security = New-Object Security.AccessControl.DirectorySecurity
    $security.SetSecurityDescriptorSddlForm($WorkDirSddl)
    [void][IO.Directory]::CreateDirectory($work, $security)
    if (Test-NonAdminWritable $work) {
        throw 'Could not make a folder that only administrators can change.'
    }
    # Compiling the signature checker writes files to the temporary folder.
    [Environment]::SetEnvironmentVariable('TEMP', $work, 'Process')
    [Environment]::SetEnvironmentVariable('TMP', $work, 'Process')
    Write-Host 'Done.'

    Step 3 'Downloading Harbor'
    [Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
    try { [Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12 -bor [Net.SecurityProtocolType]12288 } catch { }
    $zip = Join-Path $work 'harbor.zip'
    $client = New-Object Net.WebClient
    $signature = ''
    try {
        $client.DownloadFile($archive.Url, $zip)
        if ($PublicKey) {
            if (-not $archive.Sig) { throw 'The Harbor server did not publish a signature for this download.' }
            $signature = $client.DownloadString($archive.Sig).Trim()
        }
    } catch {
        throw ('The download from ' + $Server + ' did not work. Check that this computer is online and run this file again. Details: ' + $_.Exception.Message)
    } finally {
        $client.Dispose()
    }
    Write-Host 'Download finished.'

    Step 4 'Checking the download is complete, unchanged and from the Harbor publisher'
    if ((Get-FileSha256 $zip) -ne $archive.Sha256) {
        throw 'The downloaded file does not match what the Harbor server published, so it was not used. Run this file again. If it keeps happening, tell whoever runs your Harbor server.'
    }
    Write-Host 'The file is intact.'
    if ($PublicKey) {
        Add-Type -TypeDefinition $Ed25519Source -ReferencedAssemblies 'System.Numerics'
        if (-not [HarborEd25519]::Verify($PublicKey, $signature, $zip)) {
            throw 'The download is not signed by the Harbor publisher key, so it was not used. Tell whoever runs your Harbor server.'
        }
        Write-Host ('The signature is valid. Harbor signing key: ' + $PublicKey)
        Write-Host 'It should match the signing key shown in your Harbor app.'
    } else {
        Write-Host 'This server publishes no signing key, so only the file hash was checked.'
    }

    Step 5 'Unpacking'
    $files = Join-Path $work 'files'
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    [IO.Compression.ZipFile]::ExtractToDirectory($zip, $files)
    $setup = Join-Path $files 'harbor-setup.exe'
    if (-not (Test-Path -LiteralPath $setup)) {
        throw 'The download did not contain the Harbor setup program.'
    }
    Write-Host 'Unpacked.'

    Step 6 'Installing Harbor and linking this computer'
    & $setup install --server $Server --code $Code
    if ($LASTEXITCODE -ne 0) {
        throw ('The Harbor setup program stopped with a problem (code ' + $LASTEXITCODE + '). The lines above say what went wrong. A pairing code works once and lasts 15 minutes, so you may need a new one from Add a computer in the Harbor app.')
    }

    Write-Host ''
    Write-Host 'All done. Harbor is installed and running on this computer.' -ForegroundColor Green
    Write-Host 'It will show up in the Harbor app within a minute.'
    $exitCode = 0
} catch {
    Write-Host ''
    Write-Host 'Harbor could not be installed.' -ForegroundColor Red
    Write-Host $_.Exception.Message
} finally {
    if ($work) {
        Set-Location -LiteralPath ([Environment]::SystemDirectory)
        Remove-Item -LiteralPath $work -Recurse -Force -ErrorAction SilentlyContinue
    }
}
Wait-Close
exit $exitCode
