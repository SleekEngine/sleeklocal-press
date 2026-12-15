//go:build windows

package daemon

import (
	"strings"
	"testing"
)

func TestBuildTaskXMLAttributes(t *testing.T) {
	xmlStr := BuildTaskXML("S-1-5-21-12345", `D:\SleekLocal\slpressd.exe`, `D:\SleekLocal\data`)
	required := []string{
		"<ExecutionTimeLimit>PT0S</ExecutionTimeLimit>",
		"<Priority>5</Priority>",
		"<DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>",
		"<StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>",
		"<MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>",
		"<Interval>PT1M</Interval>",
		"<Count>3</Count>",
		"<LogonType>InteractiveToken</LogonType>",
		"<RunLevel>LeastPrivilege</RunLevel>",
		"<Arguments>serve</Arguments>",
	}
	for _, want := range required {
		if !strings.Contains(xmlStr, want) {
			t.Errorf("Task XML missing required setting %q", want)
		}
	}
}

func TestDecodeUTF16TaskXMLParsesCleanly(t *testing.T) {
	xmlStr := BuildTaskXML("S-1-5-21-12345", `D:\SleekLocal\slpressd.exe`, `D:\SleekLocal\data`)
	utf16Bytes := encodeUTF16LEWithBOM(xmlStr)
	decoded := decodeTaskXMLBytes(utf16Bytes)
	decoded = strings.Replace(decoded, `encoding="UTF-16"`, `encoding="UTF-8"`, 1)
	if !strings.Contains(decoded, "<ExecutionTimeLimit>PT0S</ExecutionTimeLimit>") {
		t.Fatalf("decoded XML missing PT0S")
	}
	if strings.Contains(decoded, `encoding="UTF-16"`) {
		t.Fatalf("decoded XML still declares UTF-16")
	}
}

func TestBuildTaskXMLFullStartAtLogon(t *testing.T) {
	xmlOn := BuildTaskXMLFull("S-1-5-21-99999", `D:\SleekLocal\slpressd.exe`, "serve --tray", `D:\SleekLocal\data`, true)
	if !strings.Contains(xmlOn, "<LogonTrigger>") || !strings.Contains(xmlOn, "<UserId>S-1-5-21-99999</UserId>") {
		t.Fatalf("expected LogonTrigger with UserId when startAtLogon=true:\n%s", xmlOn)
	}
	xmlOff := BuildTaskXMLFull("S-1-5-21-99999", `D:\SleekLocal\slpressd.exe`, "serve --tray", `D:\SleekLocal\data`, false)
	if strings.Contains(xmlOff, "<LogonTrigger>") {
		t.Fatalf("expected no LogonTrigger when startAtLogon=false:\n%s", xmlOff)
	}
}
