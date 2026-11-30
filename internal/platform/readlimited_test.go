package platform

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestReadLimitedReadsRegularFilesOnly(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "os-release")
	if err := os.WriteFile(f, []byte("ID=debian\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if data, err := readLimited(f); err != nil || string(data) != "ID=debian\n" {
		t.Fatalf("%q, %v", data, err)
	}
	if _, err := readLimited(dir); err == nil {
		t.Fatal("a directory was read")
	}
	big := filepath.Join(dir, "big")
	if err := os.WriteFile(big, make([]byte, maxReadSize+10), 0o600); err != nil {
		t.Fatal(err)
	}
	if data, err := readLimited(big); err != nil || len(data) != maxReadSize {
		t.Fatalf("%d bytes, %v", len(data), err)
	}
}

// windowsCalls are the only golang.org/x/sys/windows names the package may
// use: token and security queries, CreateFile for READ_CONTROL and
// FILE_READ_ATTRIBUTES, drive queries. None starts a process or writes.
var windowsCalls = map[string]bool{
	"GetCurrentProcessToken": true, "UTF16PtrFromString": true, "CreateFile": true, "CloseHandle": true,
	"GetFileType": true, "GetFileInformationByHandle": true, "ByHandleFileInformation": true,
	"GetSecurityInfo": true, "SECURITY_DESCRIPTOR": true, "ERROR_OBJECT_NOT_FOUND": true, "GetAce": true,
	"ACCESS_ALLOWED_ACE": true, "SID": true, "QueryDosDevice": true, "ERROR_INSUFFICIENT_BUFFER": true,
	"UTF16ToString": true, "GetDriveType": true,
	"READ_CONTROL": true, "FILE_READ_ATTRIBUTES": true, "FILE_SHARE_READ": true, "FILE_SHARE_WRITE": true,
	"FILE_SHARE_DELETE": true, "OPEN_EXISTING": true, "FILE_FLAG_OPEN_REPARSE_POINT": true,
	"FILE_FLAG_BACKUP_SEMANTICS": true, "FILE_TYPE_DISK": true, "SE_FILE_OBJECT": true,
	"OWNER_SECURITY_INFORMATION": true, "DACL_SECURITY_INFORMATION": true,
	"FILE_ATTRIBUTE_DIRECTORY": true, "FILE_ATTRIBUTE_REPARSE_POINT": true,
}

// No file of the package starts a process, and only the *_windows.go files
// use golang.org/x/sys/windows, through the names above.
func TestPackageStartsNoProcessAndWritesNoSecurity(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		alias := ""
		for _, imp := range parsed.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			switch {
			case path == "os/exec":
				t.Errorf("%s imports os/exec", f)
			case path == "golang.org/x/sys/windows":
				if !strings.HasSuffix(f, "_windows.go") {
					t.Errorf("%s imports %s", f, path)
				}
				alias = "windows"
				if imp.Name != nil {
					alias = imp.Name.Name
				}
			case strings.HasPrefix(path, "golang.org/x/sys"):
				t.Errorf("%s imports %s", f, path)
			}
		}
		ast.Inspect(parsed, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok {
				if id, ok := sel.X.(*ast.Ident); ok {
					switch {
					case alias != "" && id.Name == alias && !windowsCalls[sel.Sel.Name]:
						t.Errorf("%s uses windows.%s", f, sel.Sel.Name)
					case id.Name == "os" && (sel.Sel.Name == "StartProcess" || strings.HasPrefix(sel.Sel.Name, "Write") || sel.Sel.Name == "Create" || sel.Sel.Name == "Chmod"):
						t.Errorf("%s uses os.%s", f, sel.Sel.Name)
					}
				}
			}
			return true
		})
	}
}
