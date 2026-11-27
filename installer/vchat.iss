; V-Chat Windows installer (Inno Setup 6).
;
; Build:  iscc /DAppVersion=0.2.0 /DSourceExe=..\dist\vchat.exe installer\vchat.iss
; Silent: V-Chat-Setup-0.2.0.exe /VERYSILENT /TASKS="autostart"
;
; What it does:
;   * installs vchat.exe to Program Files (or the user's profile for a
;     per-user install) with a Start menu entry,
;   * adds a Windows Firewall rule so colleagues can reach V-Chat on private
;     and domain networks (admin installs only),
;   * optionally starts V-Chat when the user signs in.
; Chat history lives in %APPDATA%\V-Chat and is kept on uninstall.

#ifndef AppVersion
  #define AppVersion "0.0.0"
#endif
#ifndef SourceExe
  #define SourceExe "..\dist\vchat.exe"
#endif

[Setup]
AppId={{6F1B6A8E-2C4D-4E2B-9B0A-3D5C7E8F9A10}
AppName=V-Chat
AppVersion={#AppVersion}
AppVerName=V-Chat {#AppVersion}
AppPublisher=V-Chat
DefaultDirName={autopf}\V-Chat
DefaultGroupName=V-Chat
DisableProgramGroupPage=yes
PrivilegesRequired=admin
PrivilegesRequiredOverridesAllowed=dialog
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
OutputDir=..\dist
OutputBaseFilename=V-Chat-Setup-{#AppVersion}
SetupIconFile=..\cmd\vchat\winres\icon.ico
UninstallDisplayIcon={app}\vchat.exe
UninstallDisplayName=V-Chat
WizardStyle=modern
Compression=lzma2
SolidCompression=yes
; The autostart entry is per user (HKCU) by design: it is the same value the
; tray's "Start with Windows" toggle controls.
UsedUserAreasWarning=no

[Languages]
Name: "english"; MessagesFile: "compiler:Default.isl"

[Tasks]
Name: "autostart"; Description: "Start V-Chat when I sign in to Windows"; GroupDescription: "Options:"
Name: "desktopicon"; Description: "{cm:CreateDesktopIcon}"; GroupDescription: "{cm:AdditionalIcons}"; Flags: unchecked

[Files]
Source: "{#SourceExe}"; DestDir: "{app}"; DestName: "vchat.exe"; Flags: ignoreversion

[Icons]
Name: "{autoprograms}\V-Chat"; Filename: "{app}\vchat.exe"; Comment: "Chat with colleagues on the local network"
Name: "{autodesktop}\V-Chat"; Filename: "{app}\vchat.exe"; Tasks: desktopicon

[Registry]
Root: HKCU; Subkey: "Software\Microsoft\Windows\CurrentVersion\Run"; ValueType: string; ValueName: "V-Chat"; ValueData: """{app}\vchat.exe"" --background"; Tasks: autostart; Flags: uninsdeletevalue

[Run]
Filename: "{sys}\netsh.exe"; Parameters: "advfirewall firewall delete rule name=""V-Chat"""; Flags: runhidden; Check: IsAdminInstallMode
Filename: "{sys}\netsh.exe"; Parameters: "advfirewall firewall add rule name=""V-Chat"" dir=in action=allow program=""{app}\vchat.exe"" enable=yes profile=private,domain"; Flags: runhidden; Check: IsAdminInstallMode; StatusMsg: "Allowing V-Chat through Windows Firewall..."
Filename: "{app}\vchat.exe"; Description: "Start V-Chat now"; Flags: nowait postinstall skipifsilent runasoriginaluser

[UninstallRun]
Filename: "{sys}\netsh.exe"; Parameters: "advfirewall firewall delete rule name=""V-Chat"""; Flags: runhidden; RunOnceId: "RemoveFirewallRule"; Check: IsAdminInstallMode

[Code]
// V-Chat keeps running in the tray, so stop it before files are replaced
// or removed.
procedure StopVChat();
var
  ResultCode: Integer;
begin
  Exec(ExpandConstant('{sys}\taskkill.exe'), '/F /IM vchat.exe', '', SW_HIDE, ewWaitUntilTerminated, ResultCode);
  Sleep(500);
end;

function PrepareToInstall(var NeedsRestart: Boolean): String;
begin
  StopVChat();
  Result := '';
end;

function InitializeUninstall(): Boolean;
begin
  StopVChat();
  Result := True;
end;
