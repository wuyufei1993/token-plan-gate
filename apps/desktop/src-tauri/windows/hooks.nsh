!macro RefreshShellItem path
  ${If} ${FileExists} "${path}"
    System::Call 'shell32::SHChangeNotify(i 0x2000, i 0x1005, w "${path}", p 0)'
  ${EndIf}
!macroend

!macro NSIS_HOOK_POSTINSTALL
  ; SHCNE_UPDATEITEM tells Explorer to refresh the icon at an existing path.
  !insertmacro RefreshShellItem "$INSTDIR\${MAINBINARYNAME}.exe"
  !insertmacro RefreshShellItem "$SMPROGRAMS\${PRODUCTNAME}.lnk"
  !insertmacro RefreshShellItem "$DESKTOP\${PRODUCTNAME}.lnk"
!macroend

!macro NSIS_HOOK_POSTUNINSTALL
  ; 升级时卸载器会带 /UPDATE 运行，此时必须保留用户的开机启动设置，
  ; 与 installer.nsi 模板自带的清理保持一致。
  ${If} $UpdateMode <> 1
    ; 应用只在 HKCU 登记开机启动。HKCU 两行是正常路径。
    DeleteRegValue HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "TokenPlanGate"
    DeleteRegValue HKCU "Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run" "TokenPlanGate"
    ; 历史版本以管理员身份运行过时会写进 HKLM。当前安装模式是 currentUser，
    ; 卸载器不提权，这两行在标准用户下会静默失败，属尽力而为：
    ; 目标是覆盖「安装时恰好提权」的场景，普通用户则靠程序启动时自愈清理。
    DeleteRegValue HKLM "Software\Microsoft\Windows\CurrentVersion\Run" "TokenPlanGate"
    DeleteRegValue HKLM "Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run" "TokenPlanGate"
  ${EndIf}
!macroend
