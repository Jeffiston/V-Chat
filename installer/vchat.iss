; V-Chat Windows installer (Inno Setup 6).
;
; Build:  iscc /DAppVersion=0.4.0 /DSourceExe=..\dist\vchat.exe installer\vchat.iss
;         (dist\vchat.exe.sig, the signed release manifest, is included if present)
; Silent: V-Chat-Setup-0.4.0.exe /VERYSILENT /TASKS="autostart"            (for the current user)
;         V-Chat-Setup-0.4.0.exe /VERYSILENT /ALLUSERS /TASKS="autostart"  (all users, needs admin)
;
; What it does:
;   * installs vchat.exe for the current user (no admin rights needed, the
;     default) or for all users, with a Start menu entry,
;   * before starting V-Chat, looks on the network for a newer signed
;     version and installs that instead, if found,
;   * for all-users installs: adds a Windows Firewall rule (private and
;     domain networks) and lets users update the program folder, so
;     network updates work,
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
; "For me only" by default (V-Chat can then update itself); "all users" needs admin.
PrivilegesRequired=lowest
PrivilegesRequiredOverridesAllowed=dialog commandline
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

[Dirs]
; Network updates are installed by V-Chat itself, running as the user.
Name: "{app}"; Permissions: users-modify; Check: IsAdminInstallMode

[InstallDelete]
; Leftovers of a previous version or of network updates.
Type: files; Name: "{app}\vchat.exe.sig"
Type: files; Name: "{app}\vchat.exe.old"
Type: files; Name: "{app}\vchat.exe.sig.old"
Type: files; Name: "{app}\vchat.exe.failed"

[Files]
Source: "{#SourceExe}"; DestDir: "{app}"; DestName: "vchat.exe"; Flags: ignoreversion
Source: "{#SourceExe}.sig"; DestDir: "{app}"; DestName: "vchat.exe.sig"; Flags: ignoreversion skipifsourcedoesntexist

[Icons]
Name: "{autoprograms}\V-Chat"; Filename: "{app}\vchat.exe"; Comment: "Chat with colleagues on the local network"
Name: "{autodesktop}\V-Chat"; Filename: "{app}\vchat.exe"; Tasks: desktopicon

[Registry]
Root: HKCU; Subkey: "Software\Microsoft\Windows\CurrentVersion\Run"; ValueType: string; ValueName: "V-Chat"; ValueData: """{app}\vchat.exe"" --background"; Tasks: autostart; Flags: uninsdeletevalue

[Run]
Filename: "{sys}\netsh.exe"; Parameters: "advfirewall firewall delete rule name=""V-Chat"""; Flags: runhidden; Check: IsAdminInstallMode
Filename: "{sys}\netsh.exe"; Parameters: "advfirewall firewall add rule name=""V-Chat"" dir=in action=allow program=""{app}\vchat.exe"" enable=yes profile=private,domain"; Flags: runhidden; Check: IsAdminInstallMode; StatusMsg: "Allowing V-Chat through Windows Firewall..."
; If a colleague already runs a newer signed version, take that one instead.
Filename: "{app}\vchat.exe"; Parameters: "--update-check 8s"; StatusMsg: "Looking for a newer V-Chat on the network..."; Flags: runhidden waituntilterminated
Filename: "{app}\vchat.exe"; Description: "Start V-Chat now"; Flags: nowait postinstall skipifsilent runasoriginaluser

[UninstallDelete]
Type: files; Name: "{app}\vchat.exe.old"
Type: files; Name: "{app}\vchat.exe.sig.old"
Type: files; Name: "{app}\vchat.exe.failed"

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
