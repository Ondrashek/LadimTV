[CmdletBinding()]
param(
    [string]$Distribution
)

$wsl = Get-Command wsl.exe -ErrorAction SilentlyContinue
if (-not $wsl) {
    throw 'WSL is required. Install a Linux distribution with wsl --install.'
}

$wslArguments = @()
if ($Distribution) {
    $wslArguments += @('--distribution', $Distribution)
}
$wslArguments += @('--cd', $PSScriptRoot, '--exec', 'sh', 'synology/build-spk.sh', '--bootstrap-go')

& $wsl.Source @wslArguments
if ($LASTEXITCODE -ne 0) {
    throw "SPK build failed in WSL (exit code $LASTEXITCODE)."
}
