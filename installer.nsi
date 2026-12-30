; etf 快传 一键安装包（NSIS 3）
Unicode true
!include "MUI2.nsh"

!define APPNAME "etf快传"
!define EXE     "etf-gui.exe"

; 输出文件名可由命令行覆盖：makensis /DOUTFILE=dist\etf-windows-setup.exe
; （CI 用 ASCII 名，避免中文路径在构建服务器上出问题；本地仍默认中文名）
!ifndef OUTFILE
  !define OUTFILE "dist\${APPNAME}安装包.exe"
!endif

Name        "${APPNAME}"
OutFile     "${OUTFILE}"
InstallDir  "$PROGRAMFILES64\${APPNAME}"
InstallDirRegKey HKLM "Software\${APPNAME}" "InstallDir"
RequestExecutionLevel admin

; 打包文件来源
!define PKGDIR "dist\pkg\etf-windows-amd64"

!define MUI_ICON "gui\etf.ico"
!define MUI_UNICON "gui\etf.ico"
!define MUI_ABORTWARNING
!define MUI_FINISHPAGE_RUN         "$INSTDIR\${EXE}"
!define MUI_FINISHPAGE_RUN_TEXT    "立即运行 ${APPNAME}"
; 允许用户在安装时选择目录；升级时选旧目录即可覆盖安装
!define MUI_DIRECTORYPAGE_TEXT_TOP      "请选择 ${APPNAME} 的安装目录。$\r$\n$\r$\n升级安装时请选择与旧版本相同的目录，以便直接覆盖更新。"
!define MUI_DIRECTORYPAGE_TEXT_DESTINATION "安装目录："
!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES

!insertmacro MUI_LANGUAGE "SimpChinese"

; ---------------------------------------------------------------
; 安装前：如果旧版本还在运行，exe 被占用会导致“无法打开要写入的文件”
; 这里检测并让用户选择是否自动结束进程
; ---------------------------------------------------------------
Function .onInit
  nsExec::ExecToStack 'cmd /c tasklist /FI "IMAGENAME eq ${EXE}" /NH | find /I "${EXE}"'
  Pop $0
  Pop $1
  StrCmp $0 "0" 0 done
    MessageBox MB_OKCANCEL|MB_ICONEXCLAMATION \
      "检测到 ${APPNAME} 正在运行，安装前需要先关闭它。$\r$\n$\r$\n点击「确定」自动关闭后继续安装；$\r$\n点击「取消」请手动退出 ${APPNAME} 后再重新运行安装程序。" \
      IDOK kill
    Abort
  kill:
    ; 先温和请求关闭，再强制结束
    nsExec::Exec 'cmd /c taskkill /IM ${EXE}'
    Sleep 1500
    nsExec::Exec 'cmd /c taskkill /F /IM ${EXE}'
    nsExec::Exec 'cmd /c taskkill /F /IM etf.exe'
    Sleep 800
  done:
FunctionEnd

Section "Install"
  SetOutPath "$INSTDIR"
  File "${PKGDIR}\etf-gui.exe"
  File "${PKGDIR}\etf.exe"
  File "${PKGDIR}\etfnet.dll"
  File "${PKGDIR}\wintun.dll"
  File "${PKGDIR}\README.txt"

  ; 卸载器
  WriteUninstaller "$INSTDIR\uninstall.exe"

  ; 开始菜单快捷方式
  CreateDirectory "$SMPROGRAMS\${APPNAME}"
  CreateShortcut  "$SMPROGRAMS\${APPNAME}\${APPNAME}.lnk" "$INSTDIR\${EXE}"
  CreateShortcut  "$SMPROGRAMS\${APPNAME}\卸载${APPNAME}.lnk" "$INSTDIR\uninstall.exe"

  ; 桌面快捷方式
  CreateShortcut "$DESKTOP\${APPNAME}.lnk" "$INSTDIR\${EXE}"

  ; 记录安装目录
  WriteRegStr HKLM "Software\${APPNAME}" "InstallDir" "$INSTDIR"
  WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\${APPNAME}" \
      "DisplayName" "${APPNAME} - 跨网络文件互传工具"
  WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\${APPNAME}" \
      "UninstallString" "$INSTDIR\uninstall.exe"
  WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\${APPNAME}" \
      "DisplayIcon" "$INSTDIR\${EXE}"
SectionEnd

Section "Uninstall"
  ; 卸载前同样要确保进程已退出，否则文件删不掉
  nsExec::Exec 'cmd /c taskkill /F /IM ${EXE}'
  nsExec::Exec 'cmd /c taskkill /F /IM etf.exe'
  Sleep 800

  Delete "$INSTDIR\etf-gui.exe"
  Delete "$INSTDIR\etf.exe"
  Delete "$INSTDIR\etfnet.dll"
  Delete "$INSTDIR\wintun.dll"
  Delete "$INSTDIR\README.txt"
  Delete "$INSTDIR\uninstall.exe"
  RMDir  "$INSTDIR"

  Delete "$SMPROGRAMS\${APPNAME}\${APPNAME}.lnk"
  Delete "$SMPROGRAMS\${APPNAME}\卸载${APPNAME}.lnk"
  RMDir  "$SMPROGRAMS\${APPNAME}"
  Delete "$DESKTOP\${APPNAME}.lnk"

  DeleteRegKey HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\${APPNAME}"
  DeleteRegKey HKLM "Software\${APPNAME}"
SectionEnd
