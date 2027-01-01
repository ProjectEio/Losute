function Add-LosuteLicense([Text.StringBuilder]$document, [string]$label, [string]$directory) {
    $files = Get-ChildItem -LiteralPath $directory -File | Where-Object {
        $_.Name -match '^(LICENSE|LICENCE|COPYING|NOTICE)([.\-_].+)?$'
    }
    if (!$files) { throw "Missing license for $label" }
    [void]$document.AppendLine("`n$label`n")
    foreach ($file in $files) {
        [void]$document.AppendLine([IO.File]::ReadAllText($file.FullName))
    }
}

function Write-LosuteNotices([string]$Package, [string]$OutputFile) {
    $root = Split-Path -Parent $PSScriptRoot
    $document = [Text.StringBuilder]::new()
    Add-LosuteLicense $document (go version) (go env GOROOT)
    $modules = go list -deps -f '{{with .Module}}{{.Path}}|{{.Version}}|{{.Dir}}{{end}}' $Package | Sort-Object -Unique
    foreach ($module in $modules) {
        $name, $version, $dir = $module.Split('|')
        # The client and signaling protocol are the two first-party modules.
        # Still collect notices for every transitive third-party dependency.
        if ($name -in 'losute', 'github.com/ProjectEio/LosuteServer' -or !$dir) { continue }
        Add-LosuteLicense $document "$name $version" $dir
    }
    foreach ($name in 'react', 'react-dom', 'scheduler', 'lucide-react', '@fontsource-variable/inter', '@fontsource-variable/fredoka') {
        $dir = Join-Path $root 'web/node_modules' $name
        $version = (Get-Content -LiteralPath (Join-Path $dir 'package.json') -Raw | ConvertFrom-Json).version
        Add-LosuteLicense $document "$name $version" $dir
    }
    [void]$document.AppendLine("`nNoto Sans SC (subset)`n")
    [void]$document.AppendLine([IO.File]::ReadAllText((Join-Path $root 'web/public/Noto-OFL.txt')))
    [IO.File]::WriteAllText($OutputFile, $document.ToString())
}
