; Tether Desktop - Windows installer (Inno Setup 6).
;
; Compiled by infra/build-desktop.sh (never by hand):
;
;   ISCC.exe /DAppVersion=0.1.0 \
;           /DSourceDir=<client\build\windows\x64\runner\Release> \
;           /DBinDir=<client\assets\bin\windows> \
;           /DOutputDir=<dist\desktop> \
;           /DOutputBaseFilename=TetherDesktop-v0.1.0-windows-x64-setup \
;           /DIconFile=<client\windows\runner\resources\app_icon.ico> \
;           infra\desktop\tether-desktop.iss
;
; Installed layout (requirements.md R7.1 / R7.4, design.md "packaging (infra/)"):
;
;   %LOCALAPPDATA%\Programs\Tether Desktop\
;     tether-desktop-gui.exe          Flutter desktop app
;     data\flutter_assets\...         bundled assets (incl. assets\bin\windows)
;     bin\tether-agent.exe
;     bin\tether-control.exe          \  same directory on purpose:
;     bin\tether-control-daemon.exe   /  internal/daemon/launch.go:29-44 looks
;                                     /  for the daemon next to the CLI first,
;                                     /  PATH only as a fallback
;     unins000.exe                     uninstall entry (Start menu + Apps & features)
;
; Per-user install (PrivilegesRequired=lowest) so no UAC prompt is needed and
; nothing is written to Program Files.

#ifndef AppVersion
  #define AppVersion "0.0.0"
#endif
#ifndef SourceDir
  #define SourceDir "..\..\client\build\windows\x64\runner\Release"
#endif
#ifndef BinDir
  #define BinDir "..\..\client\assets\bin\windows"
#endif
#ifndef OutputDir
  #define OutputDir "..\..\dist\desktop"
#endif
#ifndef OutputBaseFilename
  #define OutputBaseFilename "TetherDesktop-windows-x64-setup"
#endif
#ifndef IconFile
  #define IconFile "..\..\client\windows\runner\resources\app_icon.ico"
#endif

[Setup]
AppId={{6F0B2A31-9D4C-4B7E-8A55-2C1E7D93F0B4}
AppName=Tether Desktop
AppVersion={#AppVersion}
AppVerName=Tether Desktop {#AppVersion}
AppPublisher=aceaura
AppPublisherURL=https://github.com/aceaura/tether
AppSupportURL=https://github.com/aceaura/tether
DefaultDirName={localappdata}\Programs\Tether Desktop
DefaultGroupName=Tether Desktop
DisableProgramGroupPage=yes
; Per-user install: %LOCALAPPDATA%\Programs, no elevation.
PrivilegesRequired=lowest
; No ArchitecturesAllowed / ArchitecturesInstallIn64BitMode on purpose: the tree
; lands in %LOCALAPPDATA% (no Program Files redirection involved) and the
; x64compatible keyword would require Inno Setup 6.3+.
UninstallDisplayIcon={app}\tether-desktop-gui.exe
UninstallDisplayName=Tether Desktop
SetupIconFile={#IconFile}
OutputDir={#OutputDir}
OutputBaseFilename={#OutputBaseFilename}
Compression=lzma2/fast
SolidCompression=yes
WizardStyle=modern
; The desktop app may already be running (tray resident); do not hard-fail the
; whole install on a locked file, report it instead.
CloseApplications=yes
RestartApplications=no

[Tasks]
Name: "desktopicon"; Description: "{cm:CreateDesktopIcon}"; GroupDescription: "{cm:AdditionalIcons}"; Flags: unchecked

[Files]
; Flutter release output (app + data\ + engine DLLs) straight into {app}.
Source: "{#SourceDir}\*"; DestDir: "{app}"; Flags: ignoreversion recursesubdirs createallsubdirs
; The three tether binaries, side by side (daemon launch rule, R7.4).
Source: "{#BinDir}\tether-agent.exe"; DestDir: "{app}\bin"; Flags: ignoreversion
Source: "{#BinDir}\tether-control.exe"; DestDir: "{app}\bin"; Flags: ignoreversion
Source: "{#BinDir}\tether-control-daemon.exe"; DestDir: "{app}\bin"; Flags: ignoreversion

[Icons]
Name: "{group}\Tether Desktop"; Filename: "{app}\tether-desktop-gui.exe"
Name: "{group}\Uninstall Tether Desktop"; Filename: "{uninstallexe}"
Name: "{autodesktop}\Tether Desktop"; Filename: "{app}\tether-desktop-gui.exe"; Tasks: desktopicon

[Run]
Filename: "{app}\tether-desktop-gui.exe"; Description: "{cm:LaunchProgram,Tether Desktop}"; Flags: nowait postinstall skipifsilent

; Uninstall keeps per-session runtime data: %USERPROFILE%\.tether is shared with
; the CLI / agent installs (infra/install.ps1) and must survive a desktop
; uninstall, so no [UninstallDelete] entries are declared on purpose.
