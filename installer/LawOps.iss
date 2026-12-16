; Inno Setup script for the LawOps desktop app (Inno Setup 6.6 or newer).
;
; scripts\build.ps1 compiles it after assembling the portable folder:
;
;   ISCC.exe /DAppVersion=0.1.0 /DVersionInfo=0.1.0.0 /DAppDir=<absolute path
;            of dist\LawOps> /O<dist> installer\LawOps.iss
;
; AppDir is the portable folder: LawOps.exe (x64) and/or
; ARM64\LawOps.exe, plus THIRD_PARTY_NOTICES.txt. Setup installs the build
; that matches the machine as {app}\LawOps.exe.
;
; Install mode: for the current user by default, without admin rights, in
; %LocalAppData%\Programs\LawOps. The first dialog also offers installing
; for all users (Program Files, needs admin). Silent install:
;
;   LawOps-Setup-<version>.exe /VERYSILENT /CURRENTUSER   (or /ALLUSERS)
;
; The app was called LawBridge before; the AppId did not change, so this
; Setup upgrades a LawBridge install in place (in its folder) and removes
; its old exe and shortcuts. On first start the app moves
; %AppData%\lawbridge to %AppData%\lawops.
;
; Uninstalling keeps the user's data in %AppData%\lawops: saved servers
; and the host keys they confirmed.
;
; Vietnamese.isl is the unofficial translation from Inno Setup's source
; repository, unchanged:
;   https://raw.githubusercontent.com/jrsoftware/issrc/is-6_7_3/Files/Languages/Unofficial/Vietnamese.isl
;   SHA256 826bc509b612d96ccfec89b81956640a3b56b547d194404e5ff95ae1a85babf0
; Wording fixes go in [Messages] and [CustomMessages] below.

#if Ver < EncodeVer(6, 6, 0)
  #error Inno Setup 6.6 or newer is required (wizard image sizes, dark style)
#endif
#ifndef AppVersion
  #error Define AppVersion, e.g. /DAppVersion=0.1.0
#endif
#ifndef VersionInfo
  #define VersionInfo "0.0.0.0"
#endif
#ifndef AppDir
  #error Define AppDir, the absolute path of the portable folder to package
#endif

#define ExeX64 AppDir + "\LawOps.exe"
#define ExeArm64 AppDir + "\ARM64\LawOps.exe"
#define HaveX64 FileExists(ExeX64)
#define HaveArm64 FileExists(ExeArm64)
; x64compatible covers x64 and Windows 11 on Arm (x64 emulation); arm64 also
; covers Windows 10 on Arm, which cannot run x64 programs.
#if HaveX64 && HaveArm64
  #define Archs "x64compatible or arm64"
  ; Setup leaves files with a Check out of the disk space it asks for, so
  ; add the larger of the two builds back. Setup would then also count it
  ; twice in the size shown in Apps & features, so set that size too: the
  ; build, the notices and about 5 MB of uninstaller.
  #define ExeSize (FileSize(ExeX64) > FileSize(ExeArm64) ? FileSize(ExeX64) : FileSize(ExeArm64))
  #define InstalledSize (ExeSize + FileSize(AppDir + "\THIRD_PARTY_NOTICES.txt") + 5000000)
#elif HaveX64
  #define Archs "x64compatible"
#elif HaveArm64
  #define Archs "arm64"
#else
  #error No LawOps.exe or ARM64\LawOps.exe in AppDir
#endif

[Setup]
; AppId identifies the installation for upgrades and uninstall: never change it.
AppId={{FBF34849-4723-49B9-830A-6661B9EF51D6}
AppName=LawOps
AppVersion={#AppVersion}
AppPublisher=LawOps
AppPublisherURL=https://github.com/lawless0910/LawOps
AppSupportURL=https://github.com/lawless0910/LawOps/issues
AppUpdatesURL=https://github.com/lawless0910/LawOps/releases
VersionInfoVersion={#VersionInfo}
UninstallDisplayName=LawOps
UninstallDisplayIcon={app}\LawOps.exe
; Must match appMutexNames + oldAppMutexNames in
; cmd/lawops-gui/appmutex_windows.go (the old names: an app still running
; under its old name, LawBridge).
AppMutex=LawOps.App,Global\LawOps.App,LawBridge.App,Global\LawBridge.App
SetupMutex=LawOps.Setup,Global\LawOps.Setup

PrivilegesRequired=lowest
PrivilegesRequiredOverridesAllowed=dialog
DefaultDirName={autopf}\LawOps
DisableProgramGroupPage=yes
DisableWelcomePage=no
ArchitecturesAllowed={#Archs}
ArchitecturesInstallIn64BitMode={#Archs}
MinVersion=10.0
#ifdef ExeSize
ExtraDiskSpaceRequired={#ExeSize}
UninstallDisplaySize={#InstalledSize}
#endif

WizardStyle=modern dark
WizardImageFile=wizard\large-*.png
WizardSmallImageFile=wizard\small-*.png
SetupIconFile=LawOps.ico

OutputDir=..\dist
OutputBaseFilename=LawOps-Setup-{#AppVersion}
Compression=lzma2/max
SolidCompression=yes

[Languages]
Name: "vi"; MessagesFile: "Vietnamese.isl"

[Messages]
PrivilegesRequiredOverrideText2=%1 có thể được cài đặt chỉ cho bạn, hoặc cho tất cả người dùng (yêu cầu quyền quản trị viên).
PrivilegesRequiredOverrideCurrentUser=Chỉ cài đặt cho &tôi

[CustomMessages]
CreateDesktopIcon=Tạo lối tắt trên &màn hình nền

[Tasks]
Name: "desktopicon"; Description: "{cm:CreateDesktopIcon}"; GroupDescription: "{cm:AdditionalIcons}"

[Files]
; Notices first: with solid compression, a file is reached by decompressing
; everything before it in its block, and the ARM64 build gets its own block.
Source: "{#AppDir}\THIRD_PARTY_NOTICES.txt"; DestDir: "{app}"; Flags: ignoreversion
#if HaveX64 && HaveArm64
Source: "{#ExeX64}"; DestDir: "{app}"; Check: not IsArm64; Flags: ignoreversion
Source: "{#ExeArm64}"; DestDir: "{app}"; Check: IsArm64; Flags: ignoreversion solidbreak
#elif HaveX64
Source: "{#ExeX64}"; DestDir: "{app}"; Flags: ignoreversion
#else
Source: "{#ExeArm64}"; DestDir: "{app}"; Flags: ignoreversion
#endif

[InstallDelete]
; Left over from upgrading an install made under the old name.
Type: files; Name: "{app}\LawBridge.exe"
Type: files; Name: "{autoprograms}\LawBridge.lnk"
Type: files; Name: "{autodesktop}\LawBridge.lnk"

[Icons]
Name: "{autoprograms}\LawOps"; Filename: "{app}\LawOps.exe"
Name: "{autodesktop}\LawOps"; Filename: "{app}\LawOps.exe"; Tasks: desktopicon

[Run]
; postinstall entries run as the user who started Setup, not as admin.
Filename: "{app}\LawOps.exe"; Description: "{cm:LaunchProgram,LawOps}"; Flags: nowait postinstall skipifsilent
; The app's updater runs Setup as "LawOps-Setup-<v>.exe /SILENT
; /SUPPRESSMSGBOXES /NOCANCEL /update=1" and then quits: Setup waits for it
; to close (it ends its SSH sessions first), installs in the same mode as
; before (UsePreviousPrivileges) and starts the app again.
Filename: "{app}\LawOps.exe"; Flags: nowait runasoriginaluser; Check: IsUpdate

[Code]
function IsUpdate: Boolean;
begin
  Result := ExpandConstant('{param:update|0}') = '1';
end;

function InitializeSetup: Boolean;
var
  I: Integer;
begin
  if IsUpdate then
    for I := 1 to 240 do
    begin
      if not CheckForMutexes('{#SetupSetting("AppMutex")}') then
        Break;
      Sleep(250);
    end;
  Result := True;
end;
