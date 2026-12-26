Unicode true

####
## Please note: Template replacements don't work in this file. They are provided with default defines like
## mentioned underneath.
## If the keyword is not defined, "wails_tools.nsh" will populate them with the values from ProjectInfo.
## If they are defined here, "wails_tools.nsh" will not touch them. This allows to use this project.nsi manually
## from outside of Wails for debugging and development of the installer.
##
## For development first make a wails nsis build to populate the "wails_tools.nsh":
## > wails build --target windows/amd64 --nsis
## Then you can call makensis on this file with specifying the path to your binary:
## For a AMD64 only installer:
## > makensis -DARG_WAILS_AMD64_BINARY=..\..\bin\app.exe
## For a ARM64 only installer:
## > makensis -DARG_WAILS_ARM64_BINARY=..\..\bin\app.exe
## For a installer with both architectures:
## > makensis -DARG_WAILS_AMD64_BINARY=..\..\bin\app-amd64.exe -DARG_WAILS_ARM64_BINARY=..\..\bin\app-arm64.exe
####
## The following information is taken from the ProjectInfo file, but they can be overwritten here.
####
## !define INFO_PROJECTNAME    "MyProject" # Default "{{.Name}}"
## !define INFO_COMPANYNAME    "MyCompany" # Default "{{.Info.CompanyName}}"
## !define INFO_PRODUCTNAME    "MyProduct" # Default "{{.Info.ProductName}}"
## !define INFO_PRODUCTVERSION "1.0.0"     # Default "{{.Info.ProductVersion}}"
## !define INFO_COPYRIGHT      "Copyright" # Default "{{.Info.Copyright}}"
###
## !define PRODUCT_EXECUTABLE  "Application.exe"      # Default "${INFO_PROJECTNAME}.exe"
## !define UNINST_KEY_NAME     "UninstKeyInRegistry"  # Default "${INFO_COMPANYNAME}${INFO_PRODUCTNAME}"
####
## !define REQUEST_EXECUTION_LEVEL "admin"            # Default "admin"  see also https://nsis.sourceforge.io/Docs/Chapter4.html
####
# Per-user install. Writing to Program Files needs admin UAC on every
# launch of the installer AND blocks the in-app updater (user-mode
# process can't rename an .exe it doesn't own). $LOCALAPPDATA\Programs
# is the MS-blessed user-writable install root for per-user software
# (VS Code, Slack, Discord, Electron's squirrel installers all use it).
# See https://learn.microsoft.com/en-us/windows/uwp/publish/package-version-numbering
!define REQUEST_EXECUTION_LEVEL "user"
# The uninstall entry goes to HKCU: this installer has no right to write HKLM,
# and NSIS reports no error when it cannot. The app keeps the entry's version
# after it updates itself (desktop/backend/updater/installed_windows.go).
!define WAILS_INSTALL_SCOPE "user"
####
## Include the wails tools
####
!include "wails_tools.nsh"

# The version information for this two must consist of 4 parts
VIProductVersion "${INFO_PRODUCTVERSION}.0"
VIFileVersion    "${INFO_PRODUCTVERSION}.0"

VIAddVersionKey "CompanyName"     "${INFO_COMPANYNAME}"
VIAddVersionKey "FileDescription" "${INFO_PRODUCTNAME} Installer"
VIAddVersionKey "ProductVersion"  "${INFO_PRODUCTVERSION}"
VIAddVersionKey "FileVersion"     "${INFO_PRODUCTVERSION}"
VIAddVersionKey "LegalCopyright"  "${INFO_COPYRIGHT}"
VIAddVersionKey "ProductName"     "${INFO_PRODUCTNAME}"

# Enable HiDPI support. https://nsis.sourceforge.io/Reference/ManifestDPIAware
ManifestDPIAware true

!include "MUI.nsh"

!define MUI_ICON "..\icon.ico"
!define MUI_UNICON "..\icon.ico"
# !define MUI_WELCOMEFINISHPAGE_BITMAP "resources\leftimage.bmp" #Include this to add a bitmap on the left side of the Welcome Page. Must be a size of 164x314
!define MUI_FINISHPAGE_NOAUTOCLOSE # Wait on the INSTFILES page so the user can take a look into the details of the installation steps
!define MUI_ABORTWARNING # This will warn the user if they exit from the installer.

!insertmacro MUI_PAGE_WELCOME # Welcome to the installer page.
# !insertmacro MUI_PAGE_LICENSE "resources\eula.txt" # Adds a EULA page to the installer
!insertmacro MUI_PAGE_DIRECTORY # In which folder install page.
!insertmacro MUI_PAGE_INSTFILES # Installing page.
!insertmacro MUI_PAGE_FINISH # Finished installation page.

!insertmacro MUI_UNPAGE_INSTFILES # Uinstalling page

!insertmacro MUI_LANGUAGE "English" # Set the Language of the installer

# Signing uninstall.exe, which makensis writes itself, takes two runs of it:
# -DUNINSTALLER_EXPORT=<file> hands the uninstaller out, and after it is signed
# -DUNINSTALLER_SIGNED=<file> packs the signed one instead.
!ifdef UNINSTALLER_EXPORT
    !uninstfinalize 'cp "%1" "${UNINSTALLER_EXPORT}"' = 0
!endif
!ifdef UNINSTALLER_SIGNED
    !uninstfinalize 'cp "${UNINSTALLER_SIGNED}" "%1"' = 0
!endif

Name "${INFO_PRODUCTNAME}"
OutFile "..\..\bin\${INFO_PROJECTNAME}-${ARCH}-installer.exe" # Name of the installer's file.
# User-local install root: %LOCALAPPDATA%\Programs\Vortilis\VorPilot.
# Works in tandem with REQUEST_EXECUTION_LEVEL=user above — no UAC
# prompt, and the in-app updater can overwrite the .exe because the
# user owns the whole install tree.
InstallDir "$LOCALAPPDATA\Programs\${INFO_COMPANYNAME}\${INFO_PRODUCTNAME}"
# A newer version goes where the app already is, a folder the user chose too:
# NSIS takes the folder out of the uninstaller's quoted path.
InstallDirRegKey HKCU "${UNINST_KEY}" "UninstallString"
ShowInstDetails show # This will always show the installation details.

# Instead of wails.webview2runtime: that macro packs the bootstrapper Wails
# carries, signed in 2021, which asks for administrator rights. Ours is
# refreshed by scripts/webview2-setup. "0.0.0.0" also means not installed:
# https://learn.microsoft.com/en-us/microsoft-edge/webview2/concepts/distribution#detect-if-a-webview2-runtime-is-already-installed
!define WEBVIEW2_CLIENT "Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}"
!macro installWebView2
    SetRegView 64
    ReadRegStr $0 HKLM "SOFTWARE\WOW6432Node\${WEBVIEW2_CLIENT}" "pv"
    ${If} $0 == ""
    ${OrIf} $0 == "0.0.0.0"
        ReadRegStr $0 HKCU "Software\${WEBVIEW2_CLIENT}" "pv"
    ${EndIf}
    ${If} $0 == ""
    ${OrIf} $0 == "0.0.0.0"
        SetDetailsPrint both
        DetailPrint "Installing: WebView2 Runtime"
        SetDetailsPrint listonly
        InitPluginsDir
        SetOutPath "$PLUGINSDIR\webview2"
        File "webview2\MicrosoftEdgeWebview2Setup.exe"
        ExecWait '"$PLUGINSDIR\webview2\MicrosoftEdgeWebview2Setup.exe" /silent /install'
        SetDetailsPrint both
    ${EndIf}
!macroend

# Puts "running" into $1 when FILE is there and cannot be written: Windows lets
# nobody write to the file of a running program. A file the user has no right to
# looks the same, hence both in the message. Nothing is written. The error flag
# is read once: ${Errors} clears it.
!macro checkNotRunning FILE
    ${If} ${FileExists} "${FILE}"
        ClearErrors
        FileOpen $0 "${FILE}" a
        ${If} ${Errors}
            StrCpy $1 "running"
        ${Else}
            FileClose $0
        ${EndIf}
    ${EndIf}
!macroend

# Goes on only when the app does not run. A running one keeps its file: an
# install would leave the old app under the new version, an uninstall would take
# everything but the app. After an update of itself the app runs from the .old
# file until it restarts. A silent run asks nothing and ends with code 1; an
# uninstaller's code is seen only with _?=<folder>, otherwise a copy of it in
# $TEMP does the work and nobody waits for that.
!macro stopWhileRunning
    ${Do}
        StrCpy $1 ""
        !insertmacro checkNotRunning "$INSTDIR\${PRODUCT_EXECUTABLE}"
        !insertmacro checkNotRunning "$INSTDIR\${PRODUCT_EXECUTABLE}.old"
        ${If} $1 == ""
            ${ExitDo}
        ${EndIf}
        MessageBox MB_RETRYCANCEL|MB_ICONEXCLAMATION "${INFO_PRODUCTNAME} is running, or its file in $INSTDIR cannot be changed. Close it and try again." /SD IDCANCEL IDRETRY +3
        SetErrorLevel 1
        Quit
    ${Loop}
!macroend

Function .onInit
   !insertmacro wails.checkArchitecture
FunctionEnd

Function un.onInit
    !insertmacro stopWhileRunning
FunctionEnd

# An install run as administrator before 0.19.0 did write its entry to HKLM.
# Whoever may delete it does; for others this does nothing.
!macro deleteMachineEntry
    SetRegView 64
    DeleteRegKey HKLM "${UNINST_KEY}"
!macroend

Section
    !insertmacro wails.setShellContext

    !insertmacro stopWhileRunning

    !insertmacro installWebView2

    SetOutPath $INSTDIR

    !insertmacro wails.files

    CreateShortcut "$SMPROGRAMS\${INFO_PRODUCTNAME}.lnk" "$INSTDIR\${PRODUCT_EXECUTABLE}"
    CreateShortCut "$DESKTOP\${INFO_PRODUCTNAME}.lnk" "$INSTDIR\${PRODUCT_EXECUTABLE}"

    !insertmacro wails.associateFiles
    !insertmacro wails.associateCustomProtocols

    !insertmacro deleteMachineEntry
    !insertmacro wails.writeUninstaller
SectionEnd

Section "uninstall"
    !insertmacro wails.setShellContext

    # Only what the installer and the updater put there: the folder may be one
    # the user chose, with other files in it. RMDir without /r leaves a folder
    # that is not empty. The app goes first: while its file stays, so do the
    # uninstaller and the uninstall entry, to try again.
    SetOutPath $TEMP # a current directory cannot be removed
    ClearErrors
    Delete "$INSTDIR\${PRODUCT_EXECUTABLE}"
    ${If} ${Errors}
        SetErrorLevel 1
        Abort "Cannot delete $INSTDIR\${PRODUCT_EXECUTABLE}"
    ${EndIf}
    RMDir /r "$AppData\${PRODUCT_EXECUTABLE}" # Remove the WebView2 DataPath
    Delete "$INSTDIR\${PRODUCT_EXECUTABLE}.old"
    Delete "$INSTDIR\uninstall.exe"
    RMDir "$INSTDIR"
    RMDir "$LOCALAPPDATA\Programs\${INFO_COMPANYNAME}"

    Delete "$SMPROGRAMS\${INFO_PRODUCTNAME}.lnk"
    Delete "$DESKTOP\${INFO_PRODUCTNAME}.lnk"

    !insertmacro wails.unassociateFiles
    !insertmacro wails.unassociateCustomProtocols

    !insertmacro deleteMachineEntry
    !insertmacro wails.deleteUninstaller
SectionEnd
