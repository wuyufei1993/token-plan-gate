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
  DeleteRegValue HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "TokenPlanGate"
!macroend
