; SleekLocal Press - Zero-Admin Per-User Windows Installer (Inno Setup 6)
; Built by SleekEngine (https://sleekengine.com)
; License: MIT
;
; Compile via:
;   ISCC.exe /DMyAppVersion=0.1.0 /DBinDir="<bin-dir>" /DOutDir="<out-dir>" packaging\sleeklocal-press.iss

#ifndef MyAppVersion
  #define MyAppVersion "0.1.0"
#endif

#ifndef BinDir
  #define BinDir "..\.local\release\v0.1.0\bin"
#endif

#ifndef OutDir
  #define OutDir "..\.local\release\v0.1.0"
#endif

#ifndef RepoRoot
  #define RepoRoot ".."
#endif

[Setup]
AppId={{4E8A31D6-7C2F-4B91-8D5E-2A7F91C30E42}
AppName=SleekLocal Press
AppVersion={#MyAppVersion}
AppVerName=SleekLocal Press {#MyAppVersion}
AppPublisher=SleekEngine
AppPublisherURL=https://sleekengine.com
AppSupportURL=https://github.com/SleekEngine/sleeklocal-press/issues
AppUpdatesURL=https://github.com/SleekEngine/sleeklocal-press/releases
DefaultDirName={localappdata}\Programs\SleekLocal\Press
DefaultGroupName=SleekLocal Press
DisableProgramGroupPage=yes
; Strictly per-user, zero-Admin / zero-UAC installer.
PrivilegesRequired=lowest
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
ChangesEnvironment=yes
Compression=lzma2/ultra64
SolidCompression=yes
WizardStyle=modern
SetupIconFile={#RepoRoot}\internal\tray\assets\sleeklocal.ico
UninstallDisplayIcon={app}\slpress-desktop.exe
UninstallDisplayName=SleekLocal Press
OutputDir={#OutDir}
OutputBaseFilename=SleekLocal-Press-v{#MyAppVersion}-windows-amd64-setup
LicenseFile={#RepoRoot}\LICENSE
CloseApplications=yes
RestartApplications=no

[Languages]
Name: "english"; MessagesFile: "compiler:Default.isl"

[Tasks]
Name: "addpath"; Description: "Add SleekLocal Press CLI (slpress.exe) to your user PATH"; GroupDescription: "CLI & Environment:"
Name: "desktopicon"; Description: "Create a Desktop shortcut"; GroupDescription: "Shortcuts:"; Flags: unchecked
Name: "autostart"; Description: "Start SleekLocal Press in the Windows system tray"; GroupDescription: "Background Service:"

[Files]
Source: "{#BinDir}\slpress.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#BinDir}\slpressd.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#BinDir}\slpress-desktop.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#RepoRoot}\internal\tray\assets\sleeklocal.ico"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#RepoRoot}\LICENSE"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#RepoRoot}\README.md"; DestDir: "{app}"; Flags: ignoreversion

[Icons]
Name: "{autoprograms}\SleekLocal Press\SleekLocal Press"; Filename: "{app}\slpress-desktop.exe"; IconFilename: "{app}\sleeklocal.ico"; Comment: "Launch SleekLocal Press Desktop"
Name: "{autoprograms}\SleekLocal Press\Uninstall SleekLocal Press"; Filename: "{uninstallexe}"
Name: "{autodesktop}\SleekLocal Press"; Filename: "{app}\slpress-desktop.exe"; IconFilename: "{app}\sleeklocal.ico"; Tasks: desktopicon; Comment: "Launch SleekLocal Press Desktop"

[Run]
Filename: "{app}\slpress.exe"; Parameters: "daemon start --tray"; Tasks: autostart; Description: "Start SleekLocal Press in the Windows system tray"; Flags: nowait postinstall runhidden skipifsilent
Filename: "{app}\slpress-desktop.exe"; Description: "Launch SleekLocal Press Desktop"; Flags: nowait postinstall skipifsilent

[Code]
var
  DataDirPage: TInputDirWizardPage;
  HasExistingHome: Boolean;
  ExistingHomeDir: string;

const
  DRIVE_FIXED = 3;

function GetDriveTypeW(lpRootPathName: string): Cardinal;
  external 'GetDriveTypeW@kernel32.dll stdcall';

function GetVolumeInformationW(
  lpRootPathName: string;
  lpVolumeNameBuffer: string;
  nVolumeNameSize: DWORD;
  var lpVolumeSerialNumber: DWORD;
  var lpMaximumComponentLength: DWORD;
  var lpFileSystemFlags: DWORD;
  lpFileSystemNameBuffer: string;
  nFileSystemNameSize: DWORD
): Boolean;
  external 'GetVolumeInformationW@kernel32.dll stdcall';

function IsNTFSFixedDrive(const RootPath: string): Boolean;
var
  VolName, FSName: string;
  Serial, MaxCompLen, Flags: DWORD;
  FreeBytes, TotalBytes: Int64;
begin
  Result := False;
  if GetDriveTypeW(RootPath) <> DRIVE_FIXED then
    Exit;
  VolName := StringOfChar(#0, 256);
  FSName := StringOfChar(#0, 256);
  if not GetVolumeInformationW(RootPath, VolName, 255, Serial, MaxCompLen, Flags, FSName, 255) then
    Exit;
  if Pos(#0, FSName) > 0 then
    FSName := Copy(FSName, 1, Pos(#0, FSName) - 1);
  if Uppercase(Trim(FSName)) <> 'NTFS' then
    Exit;
  if not GetSpaceOnDisk64(RootPath, FreeBytes, TotalBytes) then
    Exit;
  // Require at least 512 MB free so tiny recovery partitions are skipped.
  Result := FreeBytes >= 536870912;
end;

function PickDefaultDataDir: string;
var
  SysDrive: string;
  DriveLetter: string;
  I: Integer;
  RootPath: string;
begin
  SysDrive := 'C';
  if Length(ExpandConstant('{win}')) >= 1 then
    SysDrive := Uppercase(Copy(ExpandConstant('{win}'), 1, 1));

  for I := Ord('D') to Ord('Z') do
  begin
    DriveLetter := Chr(I);
    if DriveLetter = SysDrive then
      Continue;
    RootPath := DriveLetter + ':\';
    if IsNTFSFixedDrive(RootPath) then
    begin
      Result := DriveLetter + ':\SleekLocal-Press-Data';
      Exit;
    end;
  end;
  Result := ExpandConstant('{localappdata}\SleekLocal-Press-Data');
end;

function UnescapeTomlString(const S: string): string;
var
  I: Integer;
begin
  Result := '';
  I := 1;
  while I <= Length(S) do
  begin
    if (S[I] = '\') and (I < Length(S)) then
    begin
      case S[I + 1] of
        '\': Result := Result + '\';
        '"': Result := Result + '"';
      else
        Result := Result + S[I] + S[I + 1];
      end;
      I := I + 2;
    end
    else
    begin
      Result := Result + S[I];
      I := I + 1;
    end;
  end;
end;

function ReadExistingHomePointer: string;
var
  PointerFile, Line, KeyPart, ValPart: string;
  Lines: TArrayOfString;
  I, EqPos, Q1, Q2: Integer;
begin
  Result := '';
  PointerFile := ExpandConstant('{localappdata}\SleekLocal\Press\home.toml');
  if not FileExists(PointerFile) then
    Exit;
  if not LoadStringsFromFile(PointerFile, Lines) then
    Exit;
  for I := 0 to GetArrayLength(Lines) - 1 do
  begin
    Line := Trim(Lines[I]);
    if (Line = '') or (Line[1] = '#') then
      Continue;
    EqPos := Pos('=', Line);
    if EqPos <= 0 then
      Continue;
    KeyPart := Lowercase(Trim(Copy(Line, 1, EqPos - 1)));
    if KeyPart <> 'home' then
      Continue;
    ValPart := Trim(Copy(Line, EqPos + 1, Length(Line) - EqPos));
    if (Length(ValPart) >= 2) and (ValPart[1] = '"') then
    begin
      Q1 := 1;
      Q2 := Length(ValPart);
      while (Q2 > Q1) and (ValPart[Q2] <> '"') do
        Q2 := Q2 - 1;
      if Q2 > Q1 then
      begin
        Result := Trim(UnescapeTomlString(Copy(ValPart, Q1 + 1, Q2 - Q1 - 1)));
        if Result <> '' then
          Exit;
      end;
    end;
  end;
end;

procedure InitializeWizard;
var
  DefaultDataDir: string;
begin
  ExistingHomeDir := ReadExistingHomePointer;
  HasExistingHome := (ExistingHomeDir <> '');
  if HasExistingHome then
    DefaultDataDir := ExistingHomeDir
  else
    DefaultDataDir := PickDefaultDataDir;

  DataDirPage := CreateInputDirPage(
    wpSelectDir,
    'Choose Sites & Data Folder',
    'Where should SleekLocal Press store your WordPress sites, databases, PHP/MariaDB versions, and caches?',
    'Select a folder on any NTFS drive (defaults to your first non-system NTFS drive when available) to keep C: clean. ' +
    'Only a tiny home.toml pointer file is stored under %LOCALAPPDATA%\SleekLocal\Press.',
    False,
    'SleekLocal-Press-Data'
  );
  DataDirPage.Add('Sites & Data Folder:');
  DataDirPage.Values[0] := DefaultDataDir;
end;

function ShouldSkipPage(PageID: Integer): Boolean;
begin
  Result := False;
  // On upgrades with a valid existing home.toml pointer, preserve the user's data folder automatically.
  if HasExistingHome and (PageID = DataDirPage.ID) then
    Result := True;
end;

function GetDataDir(Param: string): string;
begin
  if HasExistingHome and (ExistingHomeDir <> '') then
  begin
    Result := ExistingHomeDir;
    Exit;
  end;
  Result := Trim(DataDirPage.Values[0]);
  if Result = '' then
    Result := PickDefaultDataDir;
end;

function EscapeTomlString(const S: string): string;
begin
  Result := S;
  StringChangeEx(Result, '\', '\\', True);
  StringChangeEx(Result, '"', '\"', True);
end;

procedure WriteHomePointerFile(const HomeDir: string);
var
  PointerDir, PointerFile, Content: string;
begin
  PointerDir := ExpandConstant('{localappdata}\SleekLocal\Press');
  ForceDirectories(PointerDir);
  PointerFile := PointerDir + '\home.toml';
  Content := 'home = "' + EscapeTomlString(HomeDir) + '"' + #13#10;
  SaveStringToFile(PointerFile, Content, False);
end;

procedure AddDirToUserPath(const Dir: string);
var
  OldPath, Remaining, Entry, CleanDir, TargetUpper, NewPath: string;
  P: Integer;
begin
  if not RegQueryStringValue(HKCU, 'Environment', 'Path', OldPath) then
    OldPath := '';
  CleanDir := RemoveBackslashUnlessRoot(Trim(Dir));
  if CleanDir = '' then
    Exit;
  TargetUpper := Uppercase(CleanDir);
  Remaining := OldPath;
  while Length(Remaining) > 0 do
  begin
    P := Pos(';', Remaining);
    if P > 0 then
    begin
      Entry := Trim(Copy(Remaining, 1, P - 1));
      Delete(Remaining, 1, P);
    end
    else
    begin
      Entry := Trim(Remaining);
      Remaining := '';
    end;
    if (Entry <> '') and (Uppercase(RemoveBackslashUnlessRoot(Entry)) = TargetUpper) then
      Exit;
  end;
  if (Length(OldPath) > 0) and (OldPath[Length(OldPath)] <> ';') then
    NewPath := OldPath + ';' + CleanDir
  else
    NewPath := OldPath + CleanDir;
  RegWriteExpandStringValue(HKCU, 'Environment', 'Path', NewPath);
end;

procedure RemoveDirFromUserPath(const Dir: string);
var
  OldPath, Entry, ResultPath, TargetUpper: string;
  P: Integer;
begin
  if not RegQueryStringValue(HKCU, 'Environment', 'Path', OldPath) then
    Exit;
  TargetUpper := Uppercase(RemoveBackslashUnlessRoot(Dir));
  ResultPath := '';
  while Length(OldPath) > 0 do
  begin
    P := Pos(';', OldPath);
    if P > 0 then
    begin
      Entry := Trim(Copy(OldPath, 1, P - 1));
      Delete(OldPath, 1, P);
    end
    else
    begin
      Entry := Trim(OldPath);
      OldPath := '';
    end;
    if (Entry <> '') and (Uppercase(RemoveBackslashUnlessRoot(Entry)) <> TargetUpper) then
    begin
      if ResultPath <> '' then
        ResultPath := ResultPath + ';';
      ResultPath := ResultPath + Entry;
    end;
  end;
  RegWriteExpandStringValue(HKCU, 'Environment', 'Path', ResultPath);
end;

procedure CurStepChanged(CurStep: TSetupStep);
var
  DataDir: string;
begin
  if CurStep = ssPostInstall then
  begin
    DataDir := GetDataDir('');
    ForceDirectories(DataDir);
    // On upgrades with a valid existing home.toml pointer, NEVER overwrite home.toml.
    if not HasExistingHome then
      WriteHomePointerFile(DataDir);
    if WizardIsTaskSelected('addpath') then
      AddDirToUserPath(ExpandConstant('{app}'));
  end;
end;

procedure CurUninstallStepChanged(CurUninstallStep: TUninstallStep);
var
  SleekExe, Args, HomeDir, CleanupTxt, CleanupCmd, CAMsg: string;
  CleanupLines: TArrayOfString;
  ResultCode, KeepChoice, I: Integer;
  UsedKeepSites: Boolean;
begin
  if CurUninstallStep = usUninstall then
  begin
    SleekExe := ExpandConstant('{app}\slpress.exe');
    if FileExists(SleekExe) then
    begin
      // Capture home.toml before `slpress uninstall` deletes it so we can locate ca-recovery\CLEANUP.txt if needed.
      HomeDir := ReadExistingHomePointer;
      UsedKeepSites := False;

      // Preserve user WordPress sites & MariaDB databases by default in silent mode, or prompt clearly.
      if UninstallSilent then
      begin
        Args := 'uninstall --yes --keep-sites';
        UsedKeepSites := True;
      end
      else
      begin
        KeepChoice := MsgBox(
          'Keep your WordPress sites and databases?' + #13#10 + #13#10 +
          'YES (Recommended — Keep Data): Preserves sites\, MariaDB databases (services\mariadb-*-data), secrets.dpapi, blueprints\, and config.toml. Removes the daemon, Scheduled Task, hosts markers, local CA, runtimes, logs, and caches.' + #13#10 + #13#10 +
          'NO (Delete Everything): Permanently deletes ALL SleekLocal Press sites, databases, blueprints, and data (fails safely if any site is marked Protected).',
          mbConfirmation,
          MB_YESNO or MB_DEFBUTTON1
        );
        if KeepChoice = IDYES then
        begin
          Args := 'uninstall --yes --keep-sites --allow-elevate';
          UsedKeepSites := True;
        end
        else
          Args := 'uninstall --yes --delete-all-sites --allow-elevate';
      end;

      Exec(SleekExe, Args, '', SW_HIDE, ewWaitUntilTerminated, ResultCode);
      // Exit code 2 = PROTECTED_SITE_BLOCKED: retry cleanly with --keep-sites so daemon/task still unload.
      if (ResultCode = 2) and (not UsedKeepSites) then
      begin
        UsedKeepSites := True;
        if UninstallSilent then
          Exec(SleekExe, 'uninstall --yes --keep-sites', '', SW_HIDE, ewWaitUntilTerminated, ResultCode)
        else
          Exec(SleekExe, 'uninstall --yes --keep-sites --allow-elevate', '', SW_HIDE, ewWaitUntilTerminated, ResultCode);
        if not UninstallSilent then
          MsgBox(
            'One or more SleekLocal Press sites are marked Protected. Your sites, databases, blueprints, and secrets were preserved; the daemon, Scheduled Task, and binaries were removed cleanly.',
            mbInformation,
            MB_OK
          );
      end;

      // Exit code 3 = uninstall completed, but the local Root CA is still trusted in Windows (recovery copy saved).
      if (ResultCode = 3) and (not UninstallSilent) then
      begin
        if UsedKeepSites and (HomeDir <> '') then
          CleanupTxt := HomeDir + '\ca-recovery\CLEANUP.txt'
        else
          CleanupTxt := ExpandConstant('{localappdata}\SleekLocal\Press\ca-recovery\CLEANUP.txt');

        CleanupCmd := '';
        if FileExists(CleanupTxt) and LoadStringsFromFile(CleanupTxt, CleanupLines) then
        begin
          for I := 0 to GetArrayLength(CleanupLines) - 1 do
          begin
            if Pos('certutil.exe -delstore Root ', CleanupLines[I]) > 0 then
            begin
              CleanupCmd := Trim(CleanupLines[I]);
              Break;
            end;
          end;
        end;

        CAMsg := 'SleekLocal was uninstalled, but its local Root CA certificate was not removed from the Windows trust store.' + #13#10 + #13#10;
        if CleanupCmd <> '' then
          CAMsg := CAMsg + 'To remove it manually, open an Administrator terminal and run:' + #13#10 + CleanupCmd + #13#10 + #13#10
        else
          CAMsg := CAMsg + 'See the saved cleanup file for the exact certutil.exe -delstore Root <thumbprint> command.' + #13#10 + #13#10;
        CAMsg := CAMsg + 'Cleanup instructions and a recovery copy of the certificate were saved to:' + #13#10 + CleanupTxt;
        MsgBox(CAMsg, mbInformation, MB_OK);
      end;
    end;
    RemoveDirFromUserPath(ExpandConstant('{app}'));
  end;
end;
