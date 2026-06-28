Set WshShell = CreateObject("WScript.Shell")
WshShell.CurrentDirectory = "C:\Users\aseem\Documents\GoPowerMon"
WshShell.Run """C:\Users\aseem\Documents\GoPowerMon\GoPowerMon.exe""", 0, False
