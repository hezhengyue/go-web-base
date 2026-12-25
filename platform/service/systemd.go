package service

// systemdScript is rendered by the kardianos v1.3.0 mini template engine.
// Do not use text/template syntax such as {{.Name}} here.
const systemdScript = `[Unit]
Description={{Description}}
ConditionFileIsExecutable={{Path | cmdEscape}}
After=network.target

[Service]
Type=simple
{{if UserName}}User={{UserName}}
{{end}}{{if WorkingDirectory}}WorkingDirectory={{WorkingDirectory | cmdEscape}}
{{end}}ExecStart={{Path | cmdEscape}}
Restart={{Restart}}
RestartSec=5s
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=full
ProtectHome=true
ReadWriteDirectories={{WorkingDirectory | cmdEscape}}/data
UMask=0077

[Install]
WantedBy=multi-user.target
`
