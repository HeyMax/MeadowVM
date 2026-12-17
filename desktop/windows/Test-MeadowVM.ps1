#Requires -Version 5.1
# Offline checks. Never invoke a real WSL distribution, installer, or browser.
param([string] $EchoArgument)
if ($PSBoundParameters.ContainsKey('EchoArgument')) {
    [Console]::OutputEncoding = [Text.UTF8Encoding]::new($false)
    [Console]::Out.WriteLine($EchoArgument)
    [Console]::Error.WriteLine('STDERR_CANARY')
    exit 0
}
. (Join-Path $PSScriptRoot 'Start-MeadowVM.ps1')

function Assert-Check([bool] $Ok, [string] $Label) {
    if (-not $Ok) { throw "Failed: $Label" }
}
function Assert-Rejected([scriptblock] $Attempt, [string] $Label) {
    $rejected = $false
    try { [void](& $Attempt) }
    catch { $rejected = $_.Exception.Data['MeadowUserMessage'] -eq 1 }
    Assert-Check $rejected $Label
}

$listing = @'
  NAME                  STATE                 VERSION
  Ubuntu-22.04          Running               1
  docker-desktop        Running               2
  Debian                已停止                2
* Ubuntu-24.04          Running               2
  Ubuntu-custom;bad     Running               2
'@
foreach ($codec in @([Text.Encoding]::Unicode, [Text.Encoding]::UTF8)) {
    $text = ConvertFrom-MeadowOutput ($codec.GetBytes($listing))
    $found = @(Get-MeadowDistributions $text)
    Assert-Check (($found -join ',') -eq 'Ubuntu-24.04,Debian') 'default-first WSL2 filtering'
}
Assert-Check (@(Get-MeadowDistributions '  Ubuntu   Stopped   1').Count -eq 0) 'WSL1 rejection'
$sample = 'http://127.0.0.1:17942/#token=' + ('a' * 64)
Assert-Check (Test-MeadowLink $sample) 'valid loopback'
foreach ($invalid in @(
    $sample.Replace('127.0.0.1','localhost'),
    $sample.Replace('127.0.0.1','127.0.0.1@outside.invalid'),
    $sample.Replace('17942','0'),
    $sample.Replace('17942','65536'),
    $sample.Replace('17942','018'),
    $sample.Substring(0,$sample.Length-1),
    ($sample + '&unused=1'),
    ($sample + [char]10 + 'extra'),
    (' ' + $sample)
)) { Assert-Check (-not (Test-MeadowLink $invalid)) 'invalid URL rejected' }

$script:WslExe = (Get-Process -Id $PID).Path
$arg = 'C:\Local apps\安装包 & tools (2)\'
$output = Invoke-MeadowWSL @('-NoLogo','-NoProfile','-NonInteractive','-File',$PSCommandPath,'-EchoArgument',$arg)
Assert-Check ($output.Code -eq 0 -and $output.Text -ceq $arg) 'path quoting and private stdout'
Assert-Rejected { ConvertTo-MeadowArgument 'a"b' } 'invalid argument'

$folder = Join-Path $PSScriptRoot ('.local/test-' + [Guid]::NewGuid().ToString('N'))
[void][IO.Directory]::CreateDirectory($folder)
try {
    $binary = Join-Path $folder 'meadowvm'
    $setup = Join-Path $folder 'install.sh'
    $sums = Join-Path $folder 'SHA256SUMS'
    [byte[]]$data = New-Object byte[] 20
    $data[0] = 127; $data[1] = 69; $data[2] = 76; $data[3] = 70
    $data[4] = 2; $data[5] = 1; $data[18] = 62
    [IO.File]::WriteAllBytes($binary,$data)
    Assert-Check ((Get-MeadowArchitecture $binary) -eq 'x86_64') 'Linux x64'
    $data[18] = 183
    [IO.File]::WriteAllBytes($binary,$data)
    Assert-Check ((Get-MeadowArchitecture $binary) -eq 'aarch64') 'Linux ARM64'
    [IO.File]::WriteAllText($setup,'fixture')
    $lines = @(
        ((Get-FileHash -LiteralPath $binary -Algorithm SHA256).Hash + '  meadowvm'),
        ((Get-FileHash -LiteralPath $setup -Algorithm SHA256).Hash + '  install.sh')
    )
    [IO.File]::WriteAllLines($sums,[string[]]$lines)
    $verified = Read-MeadowHashes $folder
    Assert-Check ($verified.Count -eq 3) 'manifest checked'

    # Mock only WSL boundary calls. This exercises the actual staging logic with
    # an argument containing a space and ensures a bad copied file blocks install.
    & {
        $script:WslExe = 'Invoke-MockInstall'
        $script:installCalls = 0
        $script:corrupt = $false
        $script:cleanups = 0
        function Invoke-MockInstall {
            $script:installCalls++
            Assert-Check (($args -join '|').StartsWith('--distribution|Ubuntu|--cd|/home/demo user/.meadowvm-wsl.a1b2c3d4e5|--exec|/usr/bin/env|')) 'Linux staging path'
            Assert-Check ($args -contains 'MEADOWVM_INSTALL_ONLY=1') 'installer must not open a browser'
            Assert-Check ($args -contains 'MEADOWVM_NO_BROWSER=1') 'no browser output'
            Assert-Check ($args[-1] -eq './install.sh') 'invoke bundled installer'
            $script:LASTEXITCODE = 0
        }
        function Invoke-MeadowLinux([string] $Distro, [string] $Folder, [string[]] $Command) {
            $out = [PSCustomObject]@{Code=0;Text=''}
            switch ($Command[0]) {
                '/usr/bin/mktemp' { $out.Text = '.meadowvm-wsl.a1b2c3d4e5' }
                '/bin/cp' { Assert-Check ($Command.Count -eq 6) 'copy only package inputs' }
                '/usr/bin/sha256sum' {
                    $leaf = $Command[-1]
                    if ($leaf.StartsWith('/')) { $out.Code = 1 }
                    elseif ($script:corrupt -and $leaf -eq 'install.sh') { $out.Text = ('0' * 64) + '  install.sh' }
                    else { $out.Text = $verified[$leaf] + '  ' + $leaf }
                }
                '/bin/rm' { Assert-Check ($Command -notcontains '-r') 'no recursive cleanup' }
                '/bin/rmdir' { $script:cleanups++ }
                default { throw 'Unexpected mock boundary call' }
            }
            return $out
        }
        Install-MeadowPackage 'Ubuntu' '/home/demo user' $verified
        $script:corrupt = $true
        Assert-Rejected { Install-MeadowPackage 'Ubuntu' '/home/demo user' $verified } 'staged hash'
        Assert-Check ($script:installCalls -eq 1 -and $script:cleanups -eq 2) 'staging success and failure cleanup'
    }
    [IO.File]::WriteAllLines($sums,[string[]]($lines + $lines))
    Assert-Rejected { Read-MeadowHashes $folder } 'duplicate manifest'
    [IO.File]::WriteAllText($sums, $lines[0])
    Assert-Rejected { Read-MeadowHashes $folder } 'incomplete manifest'
    [IO.File]::WriteAllLines($sums,[string[]]$lines)
    [IO.File]::AppendAllText($setup,'modified')
    Assert-Rejected { Read-MeadowHashes $folder } 'changed installer'
    [IO.File]::WriteAllText($binary,'invalid')
    Assert-Rejected { Get-MeadowArchitecture $binary } 'invalid ELF'
} finally {
    [IO.File]::Delete($binary)
    [IO.File]::Delete($setup)
    [IO.File]::Delete($sums)
    [IO.Directory]::Delete($folder)
}
Write-Host "PASS PowerShell $($PSVersionTable.PSVersion): WSL list, URL, quoting, ELF, staged installer and hash guards"
