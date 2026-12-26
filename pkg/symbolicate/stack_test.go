package symbolicate

import "testing"

func TestParseStackJavaAndJSLocations(t *testing.T) {
	for _, tt := range []struct {
		text, format, file string
		line, column       int
	}{
		{"at o.checkout (index.android.bundle:1:111)", FormatJS, "index.android.bundle", 1, 111},
		{"at o.checkout (https://example.com/app.js:12:34)", FormatJS, "https://example.com/app.js", 12, 34},
		{"at checkout (address at index.android.bundle:1:111)", FormatJS, "index.android.bundle", 1, 111},
		{"checkout@index.ios.bundle:2:31", FormatJS, "index.ios.bundle", 2, 31},
		{"at com.example.Cart.checkout(Cart.kt:12)", FormatJava, "Cart.kt", 12, 0},
		{"at java.base/java.lang.Thread.run(Thread.java:833)", FormatJava, "Thread.java", 833, 0},
		{"at com.example.Cart.checkout(Unknown Source)", FormatJava, "", 0, 0},
		{"at com.example.Cart.checkout(Native Method)", FormatJava, "", 0, 0},
	} {
		t.Run(tt.text, func(t *testing.T) {
			s, ok := ParseStack(tt.text)
			if !ok || s.Format != tt.format || len(s.Frames) != 1 {
				t.Fatalf("ParseStack = %+v, %v", s, ok)
			}
			f := s.Frames[0]
			if f.File != tt.file || f.Line != tt.line || f.Column != tt.column {
				t.Fatalf("location = %+v", f)
			}
		})
	}
}
