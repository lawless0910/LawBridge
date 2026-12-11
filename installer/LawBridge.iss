; Inno Setup script for the LawBridge desktop app (Inno Setup 6.6 or newer).
;
; scripts\build.ps1 compiles it after assembling the portable folder:
;
;   ISCC.exe /DAppVersion=0.1.0 /DVersionInfo=0.1.0.0 /DAppDir=<absolute path
;            of dist\LawBridge-0.1.0> /O<dist> installer\LawBridge.iss
;
; AppDir is the portable folder: LawBridge.exe (x64) and/or
; ARM64\LawBridge.exe, plus THIRD_PARTY_NOTICES.txt. Setup installs the build
; that matches the machine as {app}\LawBridge.exe.
;
; Install mode: for the current user by default, without admin rights, in
; %LocalAppData%\Programs\LawBridge. The first dialog also offers installing
; for all users (Program Files, needs admin). Silent install:
;
;   LawBridge-Setup-<version>.exe /VERYSILENT /CURRENTUSER   (or /ALLUSERS)
;
; Uninstalling keeps the user's data in %AppData%\lawbridge: saved servers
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

#define ExeX64 AppDir + "\LawBridge.exe"
#define ExeArm64 AppDir + "\ARM64\LawBridge.exe"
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
  #error No LawBridge.exe or ARM64\LawBridge.exe in AppDir
#endif

[Setup]
; AppId identifies the installation for upgrades and uninstall: never change it.
AppId={{FBF34849-4723-49B9-830A-6661B9EF51D6}
AppName=LawBridge
AppVersion={#AppVersion}
AppPublisher=LawBridge
AppPublisherURL=https://github.com/lawless0910/LawBridge
AppSupportURL=https://github.com/lawless0910/LawBridge/issues
AppUpdatesURL=https://github.com/lawless0910/LawBridge/releases
VersionInfoVersion={#VersionInfo}
UninstallDisplayName=LawBridge
UninstallDisplayIcon={app}\LawBridge.exe
; Must match appMutexNames in cmd/lawbridge-gui/appmutex_windows.go.
AppMutex=LawBridge.App,Global\LawBridge.App
SetupMutex=LawBridge.Setup,Global\LawBridge.Setup

PrivilegesRequired=lowest
PrivilegesRequiredOverridesAllowed=dialog
DefaultDirName={autopf}\LawBridge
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
SetupIconFile=LawBridge.ico

OutputDir=..\dist
OutputBaseFilename=LawBridge-Setup-{#AppVersion}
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

[Icons]
Name: "{autoprograms}\LawBridge"; Filename: "{app}\LawBridge.exe"
Name: "{autodesktop}\LawBridge"; Filename: "{app}\LawBridge.exe"; Tasks: desktopicon

[Run]
; postinstall entries run as the user who started Setup, not as admin.
Filename: "{app}\LawBridge.exe"; Description: "{cm:LaunchProgram,LawBridge}"; Flags: nowait postinstall skipifsilent
