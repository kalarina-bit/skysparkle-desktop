; Skysparkle DNS for Windows: installer.
; Build (from the project folder, after building dist\Skysparkle.exe):
;   makensis -DVERSION=1.2.0 installer/skysparkle.nsi
; Output: dist/Skysparkle-Setup.exe

Unicode true
!ifndef VERSION
  !define VERSION "1.2.0"
!endif
!define APP      "Skysparkle"
!define FULLNAME "Skysparkle DNS"
!define EXE      "Skysparkle.exe"
!define UNKEY    "Software\Microsoft\Windows\CurrentVersion\Uninstall\Skysparkle"

!include "MUI2.nsh"
!include "x64.nsh"
!include "FileFunc.nsh"

Name "${FULLNAME}"
OutFile "..\dist\Skysparkle-Setup.exe"
InstallDir "$PROGRAMFILES64\${APP}"
InstallDirRegKey HKLM "${UNKEY}" "InstallLocation"
RequestExecutionLevel admin
SetCompressor /SOLID lzma
BrandingText "${FULLNAME} ${VERSION}"

VIProductVersion "${VERSION}.0"
VIAddVersionKey /LANG=0 "ProductName" "${FULLNAME}"
VIAddVersionKey /LANG=0 "FileDescription" "${FULLNAME} Setup"
VIAddVersionKey /LANG=0 "FileVersion" "${VERSION}"
VIAddVersionKey /LANG=0 "ProductVersion" "${VERSION}"
VIAddVersionKey /LANG=0 "LegalCopyright" "GPL-3.0"

!define MUI_ICON "..\icon.ico"
!define MUI_UNICON "..\icon.ico"
!define MUI_ABORTWARNING
!define MUI_COMPONENTSPAGE_NODESC
!define MUI_FINISHPAGE_RUN "$INSTDIR\${EXE}"

!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_COMPONENTS
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES

!insertmacro MUI_LANGUAGE "English"
!insertmacro MUI_LANGUAGE "Lithuanian"
!insertmacro MUI_LANGUAGE "Russian"
!insertmacro MUI_LANGUAGE "German"
!insertmacro MUI_LANGUAGE "Japanese"
!insertmacro MUI_LANGUAGE "SimpChinese"
!insertmacro MUI_RESERVEFILE_LANGDLL

LangString SecApp      ${LANG_ENGLISH}     "Skysparkle DNS"
LangString SecApp      ${LANG_LITHUANIAN}  "Skysparkle DNS"
LangString SecApp      ${LANG_RUSSIAN}     "Skysparkle DNS"
LangString SecApp      ${LANG_GERMAN}      "Skysparkle DNS"
LangString SecApp      ${LANG_JAPANESE}    "Skysparkle DNS"
LangString SecApp      ${LANG_SIMPCHINESE} "Skysparkle DNS"
LangString SecDesktop  ${LANG_ENGLISH}     "Desktop shortcut"
LangString SecDesktop  ${LANG_LITHUANIAN}  "Nuoroda darbalaukyje"
LangString SecDesktop  ${LANG_RUSSIAN}     "Ярлык на рабочем столе"
LangString SecDesktop  ${LANG_GERMAN}      "Verknüpfung auf dem Desktop"
LangString SecDesktop  ${LANG_JAPANESE}    "デスクトップのショートカット"
LangString SecDesktop  ${LANG_SIMPCHINESE} "桌面快捷方式"
LangString AskSettings ${LANG_ENGLISH}     "Also delete your settings, statistics and downloaded blocklists?"
LangString AskSettings ${LANG_LITHUANIAN}  "Ar ištrinti ir nustatymus, statistiką bei atsisiųstus blokavimo sąrašus?"
LangString AskSettings ${LANG_RUSSIAN}     "Удалить также настройки, статистику и скачанные блок-листы?"
LangString AskSettings ${LANG_GERMAN}      "Auch Einstellungen, Statistik und heruntergeladene Blocklisten löschen?"
LangString AskSettings ${LANG_JAPANESE}    "設定、統計、ダウンロードしたブロックリストも削除しますか？"
LangString AskSettings ${LANG_SIMPCHINESE} "同时删除设置、统计数据和已下载的拦截列表吗？"

; A running copy is closed first, and Windows gets its own DNS back, so nothing
; points at 127.0.0.1 while no Skysparkle is running.
!macro StopApp
  nsExec::Exec 'taskkill /IM "${EXE}" /F'
  Sleep 800
  IfFileExists "$INSTDIR\${EXE}" 0 +2
    nsExec::Exec '"$INSTDIR\${EXE}" --restore'
!macroend

Function .onInit
  ${IfNot} ${RunningX64}
    MessageBox MB_ICONSTOP "Skysparkle DNS needs 64-bit Windows 10 or 11."
    Abort
  ${EndIf}
  SetRegView 64
  !insertmacro MUI_LANGDLL_DISPLAY
FunctionEnd

Function un.onInit
  SetRegView 64
  !insertmacro MUI_UNGETLANGUAGE
FunctionEnd

Section "!$(SecApp)" SecMain
  SectionIn RO
  !insertmacro StopApp
  SetOutPath "$INSTDIR"
  File "..\dist\${EXE}"
  WriteUninstaller "$INSTDIR\Uninstall.exe"

  SetShellVarContext all
  CreateShortcut "$SMPROGRAMS\${FULLNAME}.lnk" "$INSTDIR\${EXE}"

  WriteRegStr   HKLM "${UNKEY}" "DisplayName"     "${FULLNAME}"
  WriteRegStr   HKLM "${UNKEY}" "DisplayVersion"  "${VERSION}"
  WriteRegStr   HKLM "${UNKEY}" "Publisher"       "Skysparkle"
  WriteRegStr   HKLM "${UNKEY}" "URLInfoAbout"    "https://skysparkle.cc"
  WriteRegStr   HKLM "${UNKEY}" "DisplayIcon"     "$INSTDIR\${EXE}"
  WriteRegStr   HKLM "${UNKEY}" "InstallLocation" "$INSTDIR"
  WriteRegStr   HKLM "${UNKEY}" "UninstallString" '"$INSTDIR\Uninstall.exe"'
  WriteRegStr   HKLM "${UNKEY}" "QuietUninstallString" '"$INSTDIR\Uninstall.exe" /S'
  WriteRegDWORD HKLM "${UNKEY}" "NoModify" 1
  WriteRegDWORD HKLM "${UNKEY}" "NoRepair" 1
  ${GetSize} "$INSTDIR" "/S=0K" $0 $1 $2
  IntFmt $0 "0x%08X" $0
  WriteRegDWORD HKLM "${UNKEY}" "EstimatedSize" "$0"
SectionEnd

Section "$(SecDesktop)" SecDesktop
  SetShellVarContext all
  CreateShortcut "$DESKTOP\${FULLNAME}.lnk" "$INSTDIR\${EXE}"
SectionEnd

Section "Uninstall"
  !insertmacro StopApp
  ; the "Start with Windows" task the app creates
  nsExec::Exec 'schtasks /Delete /TN "Skysparkle" /F'

  SetShellVarContext all
  Delete "$SMPROGRAMS\${FULLNAME}.lnk"
  Delete "$DESKTOP\${FULLNAME}.lnk"
  Delete "$INSTDIR\${EXE}"
  Delete "$INSTDIR\Uninstall.exe"
  RMDir "$INSTDIR"
  DeleteRegKey HKLM "${UNKEY}"

  ; settings live per user in %LOCALAPPDATA%\Skysparkle
  SetShellVarContext current
  IfFileExists "$LOCALAPPDATA\Skysparkle\*.*" 0 done
    IfSilent done
    MessageBox MB_YESNO|MB_ICONQUESTION|MB_DEFBUTTON2 "$(AskSettings)" IDNO done
      RMDir /r "$LOCALAPPDATA\Skysparkle"
  done:
SectionEnd
