; The Windows installer for Marrow. Built by "make installer":
;
;   makensis -DVERSION=0.1.3 -DSRC=<folder with marrow.exe and marrowctl.exe> -DOUT=<Setup.exe> installer.nsi
;
; It installs for the person running it, with no administrator prompt:
;   the program    %LOCALAPPDATA%\Programs\Marrow
;   their library  %LOCALAPPDATA%\Marrow   (never touched by the uninstaller)
;   preferences    %APPDATA%\Marrow\desktop.json
; and offers a Start menu entry, a desktop shortcut, starting at sign-in and
; the notification area icon. The last two can be changed later in Marrow,
; under Settings, About.

Unicode true
SetCompressor /SOLID lzma
RequestExecutionLevel user

!include "MUI2.nsh"
!include "Sections.nsh"
!include "StrFunc.nsh"
${StrStr}

!define APP "Marrow"
!define RUNKEY "Software\Microsoft\Windows\CurrentVersion\Run"
!define UNKEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\Marrow"
; The name internal/desktop holds while the program runs.
!define MUTEX "MarrowDesktopInstance"

Name "${APP}"
OutFile "${OUT}"
InstallDir "$LOCALAPPDATA\Programs\Marrow"
InstallDirRegKey HKCU "Software\Marrow" "InstallDir"
BrandingText "Marrow ${VERSION}"

VIProductVersion "${VERSION}.0"
VIAddVersionKey "ProductName" "Marrow"
VIAddVersionKey "FileDescription" "Marrow Setup"
VIAddVersionKey "FileVersion" "${VERSION}"
VIAddVersionKey "ProductVersion" "${VERSION}"
VIAddVersionKey "LegalCopyright" ""

!define MUI_ICON "..\icons\marrow.ico"
!define MUI_UNICON "..\icons\marrow.ico"
!define MUI_ABORTWARNING
!define MUI_COMPONENTSPAGE_NODESC
!define MUI_FINISHPAGE_RUN "$INSTDIR\marrow.exe"
!define MUI_FINISHPAGE_RUN_TEXT "Start Marrow now"

!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_COMPONENTS
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "English"

; Asks a running Marrow to close, then insists. Its files cannot be replaced
; while it runs.
!macro StopMarrow
  System::Call 'kernel32::OpenMutex(i 0x100000, i 0, t "${MUTEX}") p .r0'
  ${If} $0 P<> 0
    System::Call 'kernel32::CloseHandle(p r0)'
    DetailPrint "Closing Marrow"
    nsExec::Exec 'taskkill /IM marrow.exe'
    Pop $0
    Sleep 3000
    nsExec::Exec 'taskkill /F /IM marrow.exe'
    Pop $0
    Sleep 1000
  ${EndIf}
!macroend

Section "Marrow" SecApp
  SectionIn RO
  !insertmacro StopMarrow
  SetOutPath "$INSTDIR"
  File "${SRC}\marrow.exe"
  File "${SRC}\marrowctl.exe"
  File /oname=README.md "..\..\..\README.md"
  WriteUninstaller "$INSTDIR\Uninstall.exe"

  WriteRegStr HKCU "Software\Marrow" "InstallDir" "$INSTDIR"
  WriteRegStr HKCU "${UNKEY}" "DisplayName" "Marrow"
  WriteRegStr HKCU "${UNKEY}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKCU "${UNKEY}" "Publisher" "Marrow"
  WriteRegStr HKCU "${UNKEY}" "DisplayIcon" "$INSTDIR\marrow.exe"
  WriteRegStr HKCU "${UNKEY}" "InstallLocation" "$INSTDIR"
  WriteRegStr HKCU "${UNKEY}" "URLInfoAbout" "https://github.com/usersaynoso/Marrow"
  WriteRegStr HKCU "${UNKEY}" "UninstallString" '"$INSTDIR\Uninstall.exe"'
  WriteRegStr HKCU "${UNKEY}" "QuietUninstallString" '"$INSTDIR\Uninstall.exe" /S'
  WriteRegDWORD HKCU "${UNKEY}" "NoModify" 1
  WriteRegDWORD HKCU "${UNKEY}" "NoRepair" 1
SectionEnd

Section "Start menu entry" SecMenu
  CreateShortcut "$SMPROGRAMS\Marrow.lnk" "$INSTDIR\marrow.exe"
SectionEnd

Section /o "Desktop shortcut" SecDesktop
  CreateShortcut "$DESKTOP\Marrow.lnk" "$INSTDIR\marrow.exe"
SectionEnd

Section "Start Marrow when I sign in" SecAutostart
  WriteRegStr HKCU "${RUNKEY}" "Marrow" '"$INSTDIR\marrow.exe" desktop --background'
SectionEnd

Section "Show the Marrow icon in the notification area" SecTray
SectionEnd

; Runs last, whatever was ticked: records the choices that are "off".
Section "-Choices"
  ${IfNot} ${SectionIsSelected} ${SecAutostart}
    DeleteRegValue HKCU "${RUNKEY}" "Marrow"
  ${EndIf}
  ${IfNot} ${SectionIsSelected} ${SecMenu}
    Delete "$SMPROGRAMS\Marrow.lnk"
  ${EndIf}
  CreateDirectory "$APPDATA\Marrow"
  FileOpen $0 "$APPDATA\Marrow\desktop.json" w
  ${If} ${SectionIsSelected} ${SecTray}
    FileWrite $0 '{$\r$\n  "tray": true$\r$\n}$\r$\n'
  ${Else}
    FileWrite $0 '{$\r$\n  "tray": false$\r$\n}$\r$\n'
  ${EndIf}
  FileClose $0
SectionEnd

; When Marrow is already installed, start from the choices made before, so an
; update does not quietly turn things back on.
Function .onInit
  ReadRegStr $0 HKCU "Software\Marrow" "InstallDir"
  ${If} $0 != ""
    ReadRegStr $1 HKCU "${RUNKEY}" "Marrow"
    ${If} $1 == ""
      !insertmacro UnselectSection ${SecAutostart}
    ${EndIf}
    ${IfNot} ${FileExists} "$SMPROGRAMS\Marrow.lnk"
      !insertmacro UnselectSection ${SecMenu}
    ${EndIf}
    ${If} ${FileExists} "$DESKTOP\Marrow.lnk"
      !insertmacro SelectSection ${SecDesktop}
    ${EndIf}
    ${If} ${FileExists} "$APPDATA\Marrow\desktop.json"
      FileOpen $2 "$APPDATA\Marrow\desktop.json" r
      FileRead $2 $3 ; {
      FileRead $2 $3 ;   "tray": false
      FileClose $2
      ${StrStr} $4 $3 "false"
      ${If} $4 != ""
        !insertmacro UnselectSection ${SecTray}
      ${EndIf}
    ${EndIf}
  ${EndIf}
FunctionEnd

Section "Uninstall"
  !insertmacro StopMarrow
  Delete "$INSTDIR\marrow.exe"
  Delete "$INSTDIR\marrowctl.exe"
  Delete "$INSTDIR\README.md"
  Delete "$INSTDIR\Uninstall.exe"
  RMDir "$INSTDIR"
  Delete "$SMPROGRAMS\Marrow.lnk"
  Delete "$DESKTOP\Marrow.lnk"
  Delete "$APPDATA\Marrow\desktop.json"
  RMDir "$APPDATA\Marrow"
  DeleteRegValue HKCU "${RUNKEY}" "Marrow"
  DeleteRegKey HKCU "${UNKEY}"
  DeleteRegKey HKCU "Software\Marrow"
  ; The library data is the person's, not the program's.
  IfSilent +2
  MessageBox MB_OK|MB_ICONINFORMATION "Marrow was removed.$\r$\n$\r$\nYour library data is still in $LOCALAPPDATA\Marrow. Delete that folder yourself if you no longer want it."
SectionEnd
