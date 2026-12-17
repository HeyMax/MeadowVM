#Requires -Version 5.1
# Compatible with Windows PowerShell 5.1. No administrative rights on Windows.
Set-StrictMode -Version 2.0
$ErrorActionPreference = 'Stop'

function Stop-MeadowSetup([string] $Message) {
    # Only show deliberately written messages. Native launch errors can contain the URL.
    $problem = [System.Exception]::new($Message)
    $problem.Data['MeadowUserMessage'] = 1
    throw $problem
}

function Read-MeadowHashes([string] $Directory) {
    $entries = @{}
    $manifest = Join-Path $Directory 'SHA256SUMS'
    if (-not (Test-Path -LiteralPath $manifest -PathType Leaf)) {
        Stop-MeadowSetup '没有找到 SHA256SUMS，请先完整解压 Windows WSL2 安装包。'
    }
    foreach ($line in [IO.File]::ReadAllLines($manifest)) {
        if ($line -cnotmatch '\A([0-9a-fA-F]{64}) [ *](meadowvm|install\.sh)\z') {
            Stop-MeadowSetup 'SHA256SUMS 应当只列出 meadowvm 和 install.sh。'
        }
        $name = $Matches[2]
        if ($entries.ContainsKey($name)) { Stop-MeadowSetup '校验清单包含重复条目。' }
        $entries[$name] = $Matches[1].ToLowerInvariant()
    }
    foreach ($name in @('meadowvm', 'install.sh')) {
        $file = Join-Path $Directory $name
        if (-not $entries.ContainsKey($name) -or -not (Test-Path -LiteralPath $file -PathType Leaf)) {
            Stop-MeadowSetup '安装包不完整，请重新下载并完整解压。'
        }
        if ((Get-FileHash -LiteralPath $file -Algorithm SHA256).Hash -ne $entries[$name]) {
            Stop-MeadowSetup "校验失败，请重新下载原始安装包。文件：$name"
        }
    }
    $entries['SHA256SUMS'] = (Get-FileHash -LiteralPath $manifest -Algorithm SHA256).Hash
    return $entries
}

function Get-MeadowArchitecture([string] $File) {
    $inputFile = [IO.File]::OpenRead($File)
    try {
        [byte[]]$head = New-Object byte[] 20
        if ($inputFile.Read($head, 0, 20) -ne 20 -or
            [BitConverter]::ToString($head,0,6) -ne '7F-45-4C-46-02-01') {
            Stop-MeadowSetup '请选择带有 Linux 64 位程序的 WSL2 安装包。'
        }
        switch ([BitConverter]::ToUInt16($head,18)) {
            62  { return 'x86_64' }
            183 { return 'aarch64' }
            default { Stop-MeadowSetup '仅支持 x64 和 ARM64 安装包。' }
        }
    } finally { $inputFile.Dispose() }
}

function ConvertFrom-MeadowOutput([byte[]] $Bytes) {
    # Older wsl.exe writes its own messages as UTF-16LE, but child tools use UTF-8.
    if ($Bytes -contains 0 -or ($Bytes.Length -gt 1 -and $Bytes[0] -eq 255 -and $Bytes[1] -eq 254)) {
        $value = [Text.Encoding]::Unicode.GetString($Bytes)
    } else {
        $value = [Text.Encoding]::UTF8.GetString($Bytes)
    }
    return $value.TrimStart([char]0xFEFF).TrimEnd([char[]]"`r`n")
}

function Get-MeadowDistributions([string] $Listing) {
    $candidates = @()
    foreach ($row in ($Listing -split '\r?\n')) {
        # The state column is localized. Neither the state nor the heading is parsed.
        if ($row -match '^\s*(\*)?\s*((?:Debian|Ubuntu)(?:[-_.][a-zA-Z0-9._-]+)?)\s+.+?\s+2\s*$') {
            if ($Matches[1]) { $candidates = @($Matches[2]) + $candidates }
            else { $candidates += $Matches[2] }
        }
    }
    return $candidates
}

function Test-MeadowLink([string] $Value) {
    if ($Value -cnotmatch '\Ahttp://127\.0\.0\.1:([1-9][0-9]{0,4})/#token=[a-f0-9]{64}\z') { return $false }
    return [int]$Matches[1] -le 65535
}

function ConvertTo-MeadowArgument([string] $Value) {
    # ProcessStartInfo.ArgumentList is absent in .NET Framework. Use CreateProcess
    # quoting for spaces and trailing backslashes. The executable is not a shell.
    if ($Value -match '[\x00-\x1f"]') { Stop-MeadowSetup '参数含有不受支持的字符。' }
    return '"' + ($Value -replace '(\\+)$', '$1$1') + '"'
}

function Invoke-MeadowWSL([string[]] $Arguments, [int] $Timeout = 30000) {
    $info = New-Object Diagnostics.ProcessStartInfo
    $info.FileName = $script:WslExe
    $info.UseShellExecute = $false
    $info.CreateNoWindow = $true
    $info.RedirectStandardInput = $true
    $info.RedirectStandardOutput = $true
    $info.RedirectStandardError = $true
    $info.Arguments = (($Arguments | ForEach-Object { ConvertTo-MeadowArgument $_ }) -join ' ')
    $task = New-Object Diagnostics.Process
    $task.StartInfo = $info
    $buffer = New-Object IO.MemoryStream
    try {
        if (-not $task.Start()) { Stop-MeadowSetup '无法启动 Windows 的 WSL 组件。' }
        $task.StandardInput.Close()
        $stdout = $task.StandardOutput.BaseStream.CopyToAsync($buffer)
        $stderr = $task.StandardError.BaseStream.CopyToAsync([IO.Stream]::Null)
        if (-not $task.WaitForExit($Timeout)) {
            try { $task.Kill() } catch {}
            Stop-MeadowSetup '等待 WSL 超时。请确认 Ubuntu 或 Debian 已完成首次初始化。'
        }
        if (-not $stdout.Wait(3000) -or -not $stderr.Wait(3000)) { Stop-MeadowSetup 'WSL 未返回完整结果。' }
        return [PSCustomObject]@{
            Code = $task.ExitCode
            Text = (ConvertFrom-MeadowOutput ($buffer.ToArray()))
        }
    } finally { $task.Dispose(); $buffer.Dispose() }
}

function Invoke-MeadowLinux([string] $Distro, [string] $Folder, [string[]] $Command) {
    return Invoke-MeadowWSL (@('--distribution',$Distro,'--cd',$Folder,'--exec') + $Command)
}

function Test-MeadowLinuxHash([string] $Distro, [string] $Folder, [string] $Name, [string] $Expected) {
    $digest = Invoke-MeadowLinux $Distro $Folder @('/usr/bin/sha256sum','--',$Name)
    return ($digest.Code -eq 0 -and $digest.Text -match '^([0-9a-f]{64}) ' -and $Matches[1] -eq $Expected)
}

function Install-MeadowPackage([string] $Distro, [string] $HomeDir, [hashtable] $Hashes) {
    $destination = "$HomeDir/.local/bin"
    $location = "$destination/meadowvm"
    $variables = @('/usr/bin/env','PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin',
        'MEADOWVM_NO_BROWSER=1','MEADOWVM_INSTALL_ONLY=1',"MEADOWVM_BIN_DIR=$destination","MEADOWVM_HOME=$HomeDir/.meadowvm")
    $installed = Test-MeadowLinuxHash $Distro $HomeDir $location $Hashes['meadowvm']
    if ($installed) {
        $check = Invoke-MeadowLinux $Distro $HomeDir ($variables + @($location,'doctor'))
        if ($check.Code -eq 0) { return }
    }
    $temporary = Invoke-MeadowLinux $Distro $HomeDir @('/usr/bin/mktemp','-d','--','.meadowvm-wsl.XXXXXXXXXX')
    if ($temporary.Code -ne 0 -or $temporary.Text -cnotmatch '\A\.meadowvm-wsl\.[A-Za-z0-9]{10}\z') {
        Stop-MeadowSetup '无法在 Linux 用户目录创建私有安装目录。'
    }
    $stage = "$HomeDir/$($temporary.Text)"
    try {
        $copy = Invoke-MeadowLinux $Distro $PSScriptRoot @('/bin/cp','--','meadowvm','install.sh','SHA256SUMS',$stage)
        if ($copy.Code -ne 0) { Stop-MeadowSetup 'WSL 读取安装包失败。请把完整文件夹解压到本机 Windows 磁盘。' }
        foreach ($name in @('meadowvm','install.sh','SHA256SUMS')) {
            if (-not (Test-MeadowLinuxHash $Distro $stage $name $Hashes[$name])) {
                Stop-MeadowSetup '复制到 WSL 后校验失败，安装已停止。'
            }
        }
        Write-Host '正在安装本地程序。缺少依赖时将使用发行版的软件源，sudo 提示时请输入 Linux 用户密码。'
        # Preserve the terminal for sudo. INSTALL_ONLY prevents install.sh from printing a login link here.
        $arguments = @('--distribution',$Distro,'--cd',$stage,'--exec') + $variables + @('/bin/sh','./install.sh')
        & $script:WslExe @arguments
        if ($LASTEXITCODE -ne 0) { Stop-MeadowSetup '安装未完成，请检查上方的 Linux 软件源、权限和依赖提示。' }
    } finally {
        # The stage is a new, exact mktemp child. Never delete recursively.
        [void](Invoke-MeadowLinux $Distro $HomeDir @('/bin/rm','-f','--',"$stage/meadowvm","$stage/install.sh","$stage/SHA256SUMS"))
        [void](Invoke-MeadowLinux $Distro $HomeDir @('/bin/rmdir','--',$stage))
    }
}

function Test-MeadowForwarding([int] $Port) {
    # Probe without the fragment so the ticket cannot be sent to another local listener.
    for ($i=0; $i -lt 7; $i++) {
        $response = $null
        try {
            $web = [Net.HttpWebRequest]::Create("http://127.0.0.1:$Port/")
            $web.AllowAutoRedirect = $false
            $web.Proxy = $null
            $web.Timeout = 1000
            $web.ReadWriteTimeout = 1000
            $response = $web.GetResponse()
            if ([int]$response.StatusCode -ne 200) { return $false }
            $reader = [IO.StreamReader]::new($response.GetResponseStream())
            try {
                $buffer = New-Object char[] 4096
                $count = $reader.ReadBlock($buffer,0,$buffer.Length)
                return ([string]::new($buffer,0,$count) -cmatch '<title>MeadowVM</title>')
            } finally { $reader.Dispose() }
        } catch {
            Start-Sleep -Milliseconds 350
        } finally { if ($null -ne $response) { $response.Dispose() } }
    }
    return $false
}

function Start-MeadowWSL {
    $guide = '请先通过 Windows 的 WSL 安装并初始化 Ubuntu 或 Debian，使用 WSL 2 和普通 Linux 账户。说明见 README-Windows.md。'
    $script:WslExe = Join-Path $env:SystemRoot 'System32\wsl.exe'
    if ([Environment]::Is64BitOperatingSystem -and -not [Environment]::Is64BitProcess) {
        $script:WslExe = Join-Path $env:SystemRoot 'Sysnative\wsl.exe'
    }
    if (-not (Test-Path -LiteralPath $script:WslExe -PathType Leaf)) { Stop-MeadowSetup $guide }
    Write-Host 'MeadowVM · 正在检查安装包和 WSL 2…'
    $hashes = Read-MeadowHashes $PSScriptRoot
    $architecture = Get-MeadowArchitecture (Join-Path $PSScriptRoot 'meadowvm')
    $list = Invoke-MeadowWSL @('--list','--verbose')
    if ($list.Code -ne 0) { Stop-MeadowSetup $guide }
    $distro = $null
    foreach ($candidate in @(Get-MeadowDistributions $list.Text)) {
        $os = Invoke-MeadowLinux $candidate '~' @('/bin/cat','/etc/os-release')
        if ($os.Code -ne 0 -or $os.Text -notmatch '(?m)^ID="?(ubuntu|debian)"?\s*$') { continue }
        $uid = Invoke-MeadowLinux $candidate '~' @('/usr/bin/id','-u')
        if ($uid.Code -eq 0 -and $uid.Text -match '^[1-9][0-9]*$') { $distro = $candidate; break }
    }
    if (-not $distro) { Stop-MeadowSetup $guide }
    Write-Host "使用 $distro (WSL 2)。"
    $machine = Invoke-MeadowLinux $distro '~' @('/bin/uname','-m')
    if ($machine.Code -ne 0 -or $machine.Text -ne $architecture) {
        Stop-MeadowSetup '安装包与 WSL 处理器架构不匹配。x86_64 请选择 amd64，aarch64 请选择 arm64。'
    }
    $folder = Invoke-MeadowLinux $distro '~' @('/bin/pwd','-P')
    if ($folder.Code -ne 0 -or $folder.Text -notmatch '^/home/[^/\x00-\x1f]+$' -or $folder.Text -match '/\.\.?$') {
        Stop-MeadowSetup '请使用位于 /home 下、已完成首次初始化的普通 Linux 账户。'
    }
    $linuxHome = $folder.Text
    Install-MeadowPackage $distro $linuxHome $hashes
    $binary = "$linuxHome/.local/bin/meadowvm"
    if (-not (Test-MeadowLinuxHash $distro $linuxHome $binary $hashes['meadowvm'])) {
        Stop-MeadowSetup 'WSL 中的程序与安装包不一致，请检查安装目录。'
    }
    Write-Host '正在打开本机控制台…'
    $result = Invoke-MeadowLinux $distro $linuxHome @('/usr/bin/env',
        'PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin',
        "MEADOWVM_HOME=$linuxHome/.meadowvm",'MEADOWVM_NO_BROWSER=1',$binary,'up')
    if ($result.Code -ne 0 -or -not (Test-MeadowLink $result.Text)) {
        Stop-MeadowSetup 'MeadowVM 启动未成功或控制台地址无效。请查看 WSL 内的 ~/.meadowvm/server.log。'
    }
    $port = ([Uri]$result.Text).Port
    if (-not (Test-MeadowForwarding $port)) {
        Stop-MeadowSetup 'Windows 无法通过本机回环地址访问控制台。请检查 WSL 的 localhost 转发和本机端口占用。'
    }
    $open = New-Object Diagnostics.ProcessStartInfo
    $open.UseShellExecute = $true
    $open.FileName = $result.Text
    try { [void][Diagnostics.Process]::Start($open) }
    catch { Stop-MeadowSetup '无法打开默认浏览器，请检查 Windows 浏览器设置。' }
    finally { $open.FileName = ''; $result.Text = '' }
    Write-Host '已请求默认浏览器打开 MeadowVM。'
}

if ($MyInvocation.InvocationName -ne '.') {
    try { Start-MeadowWSL }
    catch {
        if ($_.Exception.Data['MeadowUserMessage']) {
            Write-Host $_.Exception.Message -ForegroundColor Red
        } else {
            Write-Host '未能完成启动。请检查安装包、WSL 版本和本机配置，详见 README-Windows.md。' -ForegroundColor Red
        }
        exit 1
    }
}
