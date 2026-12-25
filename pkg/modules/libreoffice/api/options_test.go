package api

import (
	"fmt"
	"strings"
	"testing"
)

func TestOptions_String_MasksPassword(t *testing.T) {
	options := DefaultOptions()
	options.Password = "s3cr3t"

	for _, format := range []string{"%v", "%+v", "%s"} {
		got := fmt.Sprintf(format, options)
		if strings.Contains(got, "s3cr3t") {
			t.Errorf("%s leaks the password: %s", format, got)
		}
		if !strings.Contains(got, "Password:***") && format == "%+v" {
			t.Errorf("%s should show a masked password, got: %s", format, got)
		}
	}

	if options.Password != "s3cr3t" {
		t.Errorf("String must not modify the options, got password %q", options.Password)
	}
}

func TestOptions_String_ShowsWatermarkRotation(t *testing.T) {
	options := DefaultOptions()

	got := fmt.Sprintf("%v", options)
	if !strings.Contains(got, "NativeWatermarkRotateAngle:<nil>") {
		t.Errorf("an unset rotation should read <nil>, got: %s", got)
	}

	options.NativeWatermarkRotateAngle = new(450)

	got = fmt.Sprintf("%v", options)
	if !strings.Contains(got, "NativeWatermarkRotateAngle:450") || strings.Contains(got, "0x") {
		t.Errorf("a set rotation should read its value, not its address, got: %s", got)
	}

	if options.NativeWatermarkRotateAngle == nil || *options.NativeWatermarkRotateAngle != 450 {
		t.Errorf("String must not modify the options, got rotation %v", options.NativeWatermarkRotateAngle)
	}
}

func TestOptions_String_ShowsSheetOptions(t *testing.T) {
	options := DefaultOptions()

	unset := "RepeatRows:<nil> PrintGridlines:<nil> PrintHeadings:<nil>"
	if got := fmt.Sprintf("%v", options); !strings.Contains(got, unset) {
		t.Errorf("unset sheet options should read <nil>, got: %s", got)
	}

	options.RepeatRows, options.PrintGridlines, options.PrintHeadings = new(2), new(true), new(false)

	set := "RepeatRows:2 PrintGridlines:true PrintHeadings:false"
	if got := fmt.Sprintf("%v", options); !strings.Contains(got, set) {
		t.Errorf("set sheet options should read their values, got: %s", got)
	}
}

func TestOptions_String_ShowsPageSetup(t *testing.T) {
	options := DefaultOptions()

	unset := "MarginTop:<nil> MarginRight:<nil> MarginBottom:<nil> MarginLeft:<nil> FitToPagesWide:<nil> FitToPagesTall:<nil>"
	if got := fmt.Sprintf("%v", options); !strings.Contains(got, unset) {
		t.Errorf("an unset page setup should read <nil>, got: %s", got)
	}

	options.MarginTop, options.MarginRight, options.MarginBottom, options.MarginLeft = new(0.0), new(0.5), new(1.0), new(2.0)
	options.FitToPagesWide, options.FitToPagesTall = new(1), new(3)

	set := "MarginTop:0 MarginRight:0.5 MarginBottom:1 MarginLeft:2 FitToPagesWide:1 FitToPagesTall:3"
	if got := fmt.Sprintf("%v", options); !strings.Contains(got, set) {
		t.Errorf("a set page setup should read its values, got: %s", got)
	}
}
