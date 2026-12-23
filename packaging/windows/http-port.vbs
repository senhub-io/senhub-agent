' Show the HTTP port recorded by the elevated configuration step.
Function ShowHttpPort()
    On Error Resume Next

    Dim shell, value, port

    Set shell = CreateObject("WScript.Shell")
    Err.Clear
    value = shell.RegRead("HKLM\SOFTWARE\Sensor Factory\SenHub Agent\HttpPort")
    If Err.Number <> 0 Then
        ShowHttpPort = 1
        Exit Function
    End If

    Err.Clear
    value = CStr(value)
    If Err.Number <> 0 Then
        ShowHttpPort = 1
        Exit Function
    End If

    If Len(value) = 0 Then
        ShowHttpPort = 1
        Exit Function
    End If

    If Not IsNumeric(value) Then
        ShowHttpPort = 1
        Exit Function
    End If

    Err.Clear
    port = CDbl(value)
    If Err.Number <> 0 Then
        ShowHttpPort = 1
        Exit Function
    End If

    If port < 1 Then
        ShowHttpPort = 1
        Exit Function
    End If

    If port > 65535 Then
        ShowHttpPort = 1
        Exit Function
    End If

    If port <> Fix(port) Then
        ShowHttpPort = 1
        Exit Function
    End If

    If port = 8080 Then
        Session.Property("WIXUI_EXITDIALOGOPTIONALTEXT") = ""
    Else
        Session.Property("WIXUI_EXITDIALOGOPTIONALTEXT") = "The web console and the PRTG / Nagios endpoints use port " & port & ", as written in the configuration."
    End If

    ShowHttpPort = 1
End Function
