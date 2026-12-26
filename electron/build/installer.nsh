; Reliant — NSIS installer hooks (Windows)
;
; Purpose: make the `reliant` CLI available on the user's PATH at install time
; so users do not need to launch the GUI to get the terminal command working.
;
; What this does:
;   1. After install: copy reliant-backend.exe to $INSTDIR\cli\reliant.exe and
;      add $INSTDIR\cli to the *user* PATH (HKCU\Environment\Path).
;   2. Broadcast WM_SETTINGCHANGE so newly-opened terminals pick up the new
;      PATH without a logout/login.
;   3. After uninstall: strip $INSTDIR\cli from PATH and delete the CLI binary.
;
; Why per-user PATH (HKCU) and not per-machine (HKLM):
;   - electron-builder defaults to perMachine: false; HKCU does not require
;     elevation. Matches the no-sudo first-run install path on macOS/Linux.
;
; Implementation notes:
;   - We intentionally avoid third-party NSIS string plugins (StrContains,
;     StrRep) to keep the build dependency-free. PATH manipulation is done
;     with the built-in `${WordFind}` and `${WordReplace}`, on ";<PATH>;", so
;     ";<dir>;" matches a whole entry wherever it stands (never "<dir>2").
;   - electron-builder injects this file via NSIS `include` (see
;     electron-builder.common.js `nsis.include`).

!include "LogicLib.nsh"
!include "WordFunc.nsh"
!include "FileFunc.nsh"
!include "WinMessages.nsh"
!include "x64.nsh"

!insertmacro WordFind
!insertmacro WordReplace

; ---------------------------------------------------------------------------
; Helper: pick the arch subdirectory containing the embedded backend binary.
; electron-builder ships the backend under one of:
;   $INSTDIR\resources\server\win32-amd64\reliant-backend.exe
;   $INSTDIR\resources\server\win32-arm64\reliant-backend.exe
; build/one-backend.js leaves one per installer. arm64 is only ever picked on
; an ARM machine, so a second one (releases up to v1.90.0 shipped both) cannot
; put a binary on PATH that this machine cannot run.
; ---------------------------------------------------------------------------
!macro _ReliantPickArchDir OutVar
  StrCpy ${OutVar} ""
  ${If} ${FileExists} "$INSTDIR\resources\server\win32-amd64\reliant-backend.exe"
    StrCpy ${OutVar} "win32-amd64"
  ${EndIf}
  ${If} ${IsNativeARM64}
  ${AndIf} ${FileExists} "$INSTDIR\resources\server\win32-arm64\reliant-backend.exe"
    StrCpy ${OutVar} "win32-arm64"
  ${EndIf}
!macroend

; ---------------------------------------------------------------------------
; Helper: read the user PATH into OutVar. The error flag is set when there is a
; PATH that cannot be edited safely: one too long for an NSIS string reads as
; empty, and writing that back would erase it. No PATH at all is "", no error.
; Extra is what the caller adds to the PATH while editing it. Clobbers $3, $4.
; ---------------------------------------------------------------------------
!macro _ReliantReadUserPath OutVar Extra
  ClearErrors
  ReadRegStr ${OutVar} HKCU "Environment" "Path"
  ${If} ${Errors}
    StrCpy ${OutVar} ""
    StrCpy $3 0
    ${Do}
      ClearErrors
      EnumRegValue $4 HKCU "Environment" $3
      ${If} ${Errors}
      ${OrIf} $4 == ""
        ClearErrors
        ${ExitDo}
      ${EndIf}
      ${If} $4 == "Path"
        SetErrors
        ${ExitDo}
      ${EndIf}
      IntOp $3 $3 + 1
    ${Loop}
  ${Else}
    StrLen $3 "${OutVar}${Extra}"
    IntOp $4 ${NSIS_MAX_STRLEN} - 1
    ClearErrors
    ${If} $3 >= $4
      SetErrors
    ${EndIf}
  ${EndIf}
!macroend

; ---------------------------------------------------------------------------
; customInstall — runs after electron-builder lays down the app files.
; ---------------------------------------------------------------------------
!macro customInstall
  Push $0
  Push $1
  Push $2
  Push $3
  Push $4

  !insertmacro _ReliantPickArchDir $0
  ${If} $0 != ""
    CreateDirectory "$INSTDIR\cli"
    CopyFiles /SILENT "$INSTDIR\resources\server\$0\reliant-backend.exe" "$INSTDIR\cli\reliant.exe"
    ; The copy is this app's: `reliant update` reads the owner from the marker
    ; beside it and defers to the app's updater (internal/cliupdate).
    FileOpen $1 "$INSTDIR\cli\reliant.exe.managed-by" w
    FileWrite $1 "reliant-desktop$\r$\n"
    FileClose $1

    ; Add $INSTDIR\cli to the user PATH if not already present.
    !insertmacro _ReliantReadUserPath $1 ";;$INSTDIR\cli;"
    ${IfNot} ${Errors}
      ${If} $1 == ""
        WriteRegExpandStr HKCU "Environment" "Path" "$INSTDIR\cli"
      ${Else}
        ; "E*" counts the delimiters and sets the error flag when there is none.
        ClearErrors
        ${WordFind} ";$1;" ";$INSTDIR\cli;" "E*" $2
        ${If} ${Errors}
          StrCpy $2 $1 1 -1
          ${If} $2 == ";"
            WriteRegExpandStr HKCU "Environment" "Path" "$1$INSTDIR\cli"
          ${Else}
            WriteRegExpandStr HKCU "Environment" "Path" "$1;$INSTDIR\cli"
          ${EndIf}
        ${EndIf}
      ${EndIf}
    ${EndIf}
    ClearErrors

    ; Broadcast WM_SETTINGCHANGE so new shells see the updated PATH.
    SendMessage ${HWND_BROADCAST} ${WM_WININICHANGE} 0 "STR:Environment" /TIMEOUT=5000
  ${EndIf}

  Pop $4
  Pop $3
  Pop $2
  Pop $1
  Pop $0
!macroend

; ---------------------------------------------------------------------------
; customUnInstall — strip the CLI from PATH and delete the helper binary.
; ---------------------------------------------------------------------------
!macro customUnInstall
  Push $0
  Push $1
  Push $3
  Push $4

  !insertmacro _ReliantReadUserPath $0 ";;"
  ${IfNot} ${Errors}
  ${AndIf} $0 != ""
    ${WordReplace} ";$0;" ";$INSTDIR\cli;" ";" "+" $1
    ${If} $1 != ";$0;"
      ; Drop the two separators added around the PATH.
      StrCpy $1 $1 "" 1
      StrCpy $1 $1 -1
      WriteRegExpandStr HKCU "Environment" "Path" "$1"
      SendMessage ${HWND_BROADCAST} ${WM_WININICHANGE} 0 "STR:Environment" /TIMEOUT=5000
    ${EndIf}
  ${EndIf}
  ClearErrors

  Delete "$INSTDIR\cli\reliant.exe"
  Delete "$INSTDIR\cli\reliant.exe.managed-by"
  RMDir  "$INSTDIR\cli"

  Pop $4
  Pop $3
  Pop $1
  Pop $0
!macroend
