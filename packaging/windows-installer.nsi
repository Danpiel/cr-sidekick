!ifndef VERSION
  !error "VERSION is required"
!endif
!ifndef ARCH
  !error "ARCH is required"
!endif
!ifndef SOURCE
  !error "SOURCE is required"
!endif
!ifndef ICON
  !error "ICON is required"
!endif
!ifndef OUTPUT
  !error "OUTPUT is required"
!endif

Unicode True
RequestExecutionLevel user
SetCompressor /SOLID lzma

!include "MUI2.nsh"
!include "LogicLib.nsh"
!include "FileFunc.nsh"

; The app was Chronicle Sidekick until 0.25.0, and its executable, registry keys and Run value kept that name until
; 0.39.0. A setup run over such an install stays in its folder and takes the place of all of them (OLD_*).
!define PRODUCT_NAME "CR Sidekick"
!define PRODUCT_PUBLISHER "Chain Reaction"
!define PRODUCT_WEB_SITE "https://cr.danpiel.net"
!define PRODUCT_EXE "cr-sidekick.exe"
!define OLD_EXE "chronicle-sidekick.exe"
!define PRODUCT_REG_KEY "Software\CR Sidekick"
!define OLD_REG_KEY "Software\Chronicle Sidekick"
!define PRODUCT_UNINSTALL_KEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\CR Sidekick"
!define OLD_UNINSTALL_KEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\Chronicle Sidekick"
!define PRODUCT_MENU "$SMPROGRAMS\CR Sidekick"
!define OLD_MENU "$SMPROGRAMS\Chronicle Sidekick"
!define PRODUCT_RUN_KEY "Software\Microsoft\Windows\CurrentVersion\Run"
!define PRODUCT_RUN_VALUE "CR Sidekick"
!define OLD_RUN_VALUE "com.chronicle.uploader"
!define PRODUCT_APPROVED_KEY "Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run"

Name "${PRODUCT_NAME} ${VERSION}"
OutFile "${OUTPUT}"
InstallDir "$LOCALAPPDATA\Programs\CR Sidekick"
InstallDirRegKey HKCU "${PRODUCT_REG_KEY}" "InstallDir"
BrandingText "${PRODUCT_NAME}"

!define MUI_ABORTWARNING
!define MUI_ICON "${ICON}"
!define MUI_UNICON "${ICON}"
!define MUI_FINISHPAGE_RUN "$INSTDIR\${PRODUCT_EXE}"
!define MUI_FINISHPAGE_RUN_TEXT "$(RUN_TEXT)"

!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH

!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES

; The first language is the fallback; Windows' own language picks the other.
!insertmacro MUI_LANGUAGE "English"
!insertmacro MUI_LANGUAGE "Russian"

LangString RUN_TEXT ${LANG_ENGLISH} "Start CR Sidekick"
LangString RUN_TEXT ${LANG_RUSSIAN} "Запустить CR Sidekick"

; A running Sidekick keeps its executable locked: the setup then stops at "Error opening file for writing", and the
; uninstaller leaves the program behind. The installed copy is asked to quit (0.38 and later know -quit and wait until
; the running one has saved its state); an older or a hung one is ended. No copy running is no error.
!macro QUIT_SIDEKICK EXE
  ${If} ${FileExists} "$INSTDIR\${EXE}"
    nsExec::Exec '"$INSTDIR\${EXE}" -quit'
    Pop $0
    ${If} $0 != "0"
      nsExec::Exec '"$SYSDIR\taskkill.exe" /F /IM ${EXE}'
      Pop $0
      Sleep 500
    ${EndIf}
  ${EndIf}
!macroend

; A shortcut the user made or pinned under a name the setup knows would be left without its program.
!macro RETARGET LINK
  ${If} ${FileExists} "${LINK}"
    CreateShortcut "${LINK}" "$INSTDIR\${PRODUCT_EXE}"
  ${EndIf}
!macroend

!macro RETARGET_LOGIN VALUE
  ReadRegStr $0 HKCU "${PRODUCT_RUN_KEY}" "${VALUE}"
  ${If} $0 != ""
    WriteRegStr HKCU "${PRODUCT_RUN_KEY}" "${VALUE}" '"$INSTDIR\${PRODUCT_EXE}" --background'
  ${EndIf}
!macroend

; Sidekick runs the setup with /S /RELAUNCH to leave the old executable name (renamesetup_windows.go). A silent setup
; has no last page to start the program from, so it does that itself, also when it could not install.
!macro RELAUNCH
  ${GetParameters} $1
  ClearErrors
  ${GetOptions} $1 "/RELAUNCH" $2
  ${IfNot} ${Errors}
    ${If} ${FileExists} "$INSTDIR\${PRODUCT_EXE}"
      Exec '"$INSTDIR\${PRODUCT_EXE}" --background --wait-for-instance'
    ${ElseIf} ${FileExists} "$INSTDIR\${OLD_EXE}"
      Exec '"$INSTDIR\${OLD_EXE}" --background --wait-for-instance'
    ${EndIf}
  ${EndIf}
!macroend

Function .onInit
  ; An install from before 0.39.0 is found by its old key, unless /D= or the present key names a folder.
  ReadRegStr $0 HKCU "${PRODUCT_REG_KEY}" "InstallDir"
  ${If} $0 == ""
  ${AndIf} $INSTDIR == "$LOCALAPPDATA\Programs\CR Sidekick"
    ReadRegStr $0 HKCU "${OLD_REG_KEY}" "InstallDir"
    ${If} $0 != ""
      StrCpy $INSTDIR $0
    ${EndIf}
  ${EndIf}
FunctionEnd

Function .onInstSuccess
  !insertmacro RELAUNCH
FunctionEnd

Function .onInstFailed
  !insertmacro RELAUNCH
FunctionEnd

Section "CR Sidekick" SectionMain
  SectionIn RO
  SetShellVarContext current
  !insertmacro QUIT_SIDEKICK "${OLD_EXE}"
  !insertmacro QUIT_SIDEKICK "${PRODUCT_EXE}"
  SetOutPath "$INSTDIR"
  File /oname=${PRODUCT_EXE} "${SOURCE}"
  WriteUninstaller "$INSTDIR\Uninstall.exe"

  ; The Start menu entries of an install from before the rename.
  Delete "${OLD_MENU}\Chronicle Sidekick.lnk"
  Delete "${OLD_MENU}\Uninstall Chronicle Sidekick.lnk"
  RMDir "${OLD_MENU}"

  ; What an install from before 0.39.0 called the program. The new one is in place by now.
  ; The old program may still be ending.
  ${ForEach} $0 1 10 + 1
    Delete "$INSTDIR\${OLD_EXE}"
    ${IfNot} ${FileExists} "$INSTDIR\${OLD_EXE}"
      ${Break}
    ${EndIf}
    Sleep 300
  ${Next}
  Delete "$INSTDIR\.${OLD_EXE}.old"
  DeleteRegKey HKCU "${OLD_UNINSTALL_KEY}"
  DeleteRegKey HKCU "${OLD_REG_KEY}"
  !insertmacro RETARGET "$DESKTOP\CR Sidekick.lnk"
  !insertmacro RETARGET "$DESKTOP\chronicle-sidekick.lnk"
  !insertmacro RETARGET "$APPDATA\Microsoft\Internet Explorer\Quick Launch\User Pinned\TaskBar\CR Sidekick.lnk"
  !insertmacro RETARGET "$APPDATA\Microsoft\Internet Explorer\Quick Launch\User Pinned\TaskBar\chronicle-sidekick.lnk"
  ; Start at login keeps its entry and gets the new path; Sidekick renames the entry itself when it starts, together
  ; with the switch Windows keeps for it.
  !insertmacro RETARGET_LOGIN "${OLD_RUN_VALUE}"
  !insertmacro RETARGET_LOGIN "${PRODUCT_RUN_VALUE}"

  CreateDirectory "${PRODUCT_MENU}"
  CreateShortcut "${PRODUCT_MENU}\CR Sidekick.lnk" "$INSTDIR\${PRODUCT_EXE}"
  CreateShortcut "${PRODUCT_MENU}\Uninstall CR Sidekick.lnk" "$INSTDIR\Uninstall.exe"

  WriteRegStr HKCU "${PRODUCT_REG_KEY}" "InstallDir" "$INSTDIR"
  WriteRegStr HKCU "${PRODUCT_UNINSTALL_KEY}" "DisplayName" "${PRODUCT_NAME}"
  WriteRegStr HKCU "${PRODUCT_UNINSTALL_KEY}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKCU "${PRODUCT_UNINSTALL_KEY}" "Publisher" "${PRODUCT_PUBLISHER}"
  WriteRegStr HKCU "${PRODUCT_UNINSTALL_KEY}" "URLInfoAbout" "${PRODUCT_WEB_SITE}"
  WriteRegStr HKCU "${PRODUCT_UNINSTALL_KEY}" "DisplayIcon" "$INSTDIR\${PRODUCT_EXE}"
  WriteRegStr HKCU "${PRODUCT_UNINSTALL_KEY}" "UninstallString" '"$INSTDIR\Uninstall.exe"'
  WriteRegDWORD HKCU "${PRODUCT_UNINSTALL_KEY}" "NoModify" 1
  WriteRegDWORD HKCU "${PRODUCT_UNINSTALL_KEY}" "NoRepair" 1
SectionEnd

Section "Uninstall"
  SetShellVarContext current
  !insertmacro QUIT_SIDEKICK "${OLD_EXE}"
  !insertmacro QUIT_SIDEKICK "${PRODUCT_EXE}"
  DeleteRegValue HKCU "${PRODUCT_RUN_KEY}" "${PRODUCT_RUN_VALUE}"
  DeleteRegValue HKCU "${PRODUCT_RUN_KEY}" "${OLD_RUN_VALUE}"
  DeleteRegValue HKCU "${PRODUCT_APPROVED_KEY}" "${PRODUCT_RUN_VALUE}"
  DeleteRegValue HKCU "${PRODUCT_APPROVED_KEY}" "${OLD_RUN_VALUE}"
  DeleteRegKey HKCU "${PRODUCT_UNINSTALL_KEY}"
  DeleteRegKey HKCU "${PRODUCT_REG_KEY}"

  Delete "${PRODUCT_MENU}\CR Sidekick.lnk"
  Delete "${PRODUCT_MENU}\Uninstall CR Sidekick.lnk"
  RMDir "${PRODUCT_MENU}"
  Delete "${OLD_MENU}\Chronicle Sidekick.lnk"
  Delete "${OLD_MENU}\Uninstall Chronicle Sidekick.lnk"
  RMDir "${OLD_MENU}"

  Delete "$INSTDIR\${PRODUCT_EXE}"
  Delete "$INSTDIR\.${PRODUCT_EXE}.old"
  Delete "$INSTDIR\${OLD_EXE}"
  Delete "$INSTDIR\Uninstall.exe"
  RMDir "$INSTDIR"
SectionEnd
