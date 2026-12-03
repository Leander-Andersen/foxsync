// Command snistub is a test double for a desktop's system tray, used by scripts/e2e-tray.sh on a headless
// machine with a private session bus. It is not part of any release build.
//
//	snistub watch <registered-file>     act as org.kde.StatusNotifierWatcher; append every registered item
//	                                    ("<unique name> <path>") to the file
//	snistub notifyd <file>              act as org.freedesktop.Notifications; append "app<TAB>summary<TAB>body" per call
//	snistub inspect <name> <path>       print the item's properties and its dbusmenu layout as JSON lines
//	snistub click <name> <path> <label> activate the menu entry with that label (what a click does)
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/signal"
	"strings"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/introspect"
	"github.com/godbus/dbus/v5/prop"
)

const (
	watcherName  = "org.kde.StatusNotifierWatcher"
	watcherPath  = "/StatusNotifierWatcher"
	itemIface    = "org.kde.StatusNotifierItem"
	menuIface    = "com.canonical.dbusmenu"
	propsIface   = "org.freedesktop.DBus.Properties"
	watcherIface = "org.kde.StatusNotifierWatcher"
)

type watcher struct {
	file  string
	conn  *dbus.Conn
	items []string
}

func (w *watcher) RegisterStatusNotifierItem(sender dbus.Sender, service string) *dbus.Error {
	name, path := string(sender), service
	if !strings.HasPrefix(service, "/") { // some items register a bus name instead of a path
		name, path = service, "/StatusNotifierItem"
	}
	f, err := os.OpenFile(w.file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err == nil {
		fmt.Fprintf(f, "%s %s\n", name, path)
		f.Close()
	}
	return nil
}

type notifyd struct {
	file string
	n    uint32
}

func (n *notifyd) Notify(app string, replaces uint32, icon, summary, body string, actions []string, hints map[string]dbus.Variant, timeout int32) (uint32, *dbus.Error) {
	f, err := os.OpenFile(n.file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err == nil {
		fmt.Fprintf(f, "%s\t%s\t%s\n", app, summary, strings.ReplaceAll(body, "\n", " / "))
		f.Close()
	}
	n.n++
	return n.n, nil
}

func (n *notifyd) GetServerInformation() (string, string, string, string, *dbus.Error) {
	return "snistub", "foxsync-tests", "1", "1.2", nil
}

func die(f string, a ...any) {
	fmt.Fprintf(os.Stderr, "snistub: "+f+"\n", a...)
	os.Exit(1)
}

func main() {
	if len(os.Args) < 3 {
		die("usage: snistub watch|inspect|click ...")
	}
	conn, err := dbus.SessionBus()
	if err != nil {
		die("session bus: %v", err)
	}
	switch os.Args[1] {
	case "watch":
		w := &watcher{file: os.Args[2], conn: conn}
		if err := conn.Export(w, watcherPath, watcherIface); err != nil {
			die("export: %v", err)
		}
		_, err := prop.Export(conn, watcherPath, prop.Map{watcherIface: {
			"IsStatusNotifierHostRegistered": {Value: true, Writable: false, Emit: prop.EmitFalse},
			"ProtocolVersion":                {Value: int32(0), Writable: false, Emit: prop.EmitFalse},
			"RegisteredStatusNotifierItems":  {Value: []string{}, Writable: false, Emit: prop.EmitFalse},
		}})
		if err != nil {
			die("props: %v", err)
		}
		_ = conn.Export(introspect.NewIntrospectable(&introspect.Node{Name: watcherPath, Interfaces: []introspect.Interface{introspect.IntrospectData, prop.IntrospectData}}), watcherPath, "org.freedesktop.DBus.Introspectable")
		rep, err := conn.RequestName(watcherName, dbus.NameFlagDoNotQueue)
		if err != nil || rep != dbus.RequestNameReplyPrimaryOwner {
			die("cannot own %s: %v %v", watcherName, rep, err)
		}
		fmt.Println("watching")
		c := make(chan os.Signal, 1)
		signal.Notify(c, os.Interrupt)
		<-c
	case "notifyd":
		// a notification daemon test double: records "<summary>\t<body>" per Notify call
		n := &notifyd{file: os.Args[2]}
		if err := conn.Export(n, "/org/freedesktop/Notifications", "org.freedesktop.Notifications"); err != nil {
			die("export: %v", err)
		}
		rep, err := conn.RequestName("org.freedesktop.Notifications", dbus.NameFlagDoNotQueue)
		if err != nil || rep != dbus.RequestNameReplyPrimaryOwner {
			die("cannot own org.freedesktop.Notifications: %v %v", rep, err)
		}
		fmt.Println("notifying")
		c := make(chan os.Signal, 1)
		signal.Notify(c, os.Interrupt)
		<-c
	case "inspect":
		if len(os.Args) < 4 {
			die("inspect <name> <path>")
		}
		inspect(conn, os.Args[2], dbus.ObjectPath(os.Args[3]))
	case "click":
		if len(os.Args) < 5 {
			die("click <name> <path> <label>")
		}
		click(conn, os.Args[2], dbus.ObjectPath(os.Args[3]), os.Args[4])
	default:
		die("unknown command")
	}
}

type node struct {
	id       int32
	label    string
	enabled  bool
	visible  bool
	typ      string
	children []node
}

func parseLayout(v any) node {
	a := v.([]any)
	n := node{id: a[0].(int32), enabled: true, visible: true}
	for k, val := range a[1].(map[string]dbus.Variant) {
		switch k {
		case "label":
			n.label = val.Value().(string)
		case "enabled":
			n.enabled = val.Value().(bool)
		case "visible":
			n.visible = val.Value().(bool)
		case "type":
			n.typ = val.Value().(string)
		}
	}
	for _, c := range a[2].([]dbus.Variant) {
		n.children = append(n.children, parseLayout(c.Value()))
	}
	return n
}

func menuLayout(conn *dbus.Conn, name string, path dbus.ObjectPath) node {
	o := conn.Object(name, path)
	var menuPath dbus.ObjectPath
	v, err := o.GetProperty(itemIface + ".Menu")
	if err != nil {
		die("Menu property: %v", err)
	}
	menuPath = v.Value().(dbus.ObjectPath)
	var rev uint32
	var layout []any
	call := conn.Object(name, menuPath).Call(menuIface+".GetLayout", 0, int32(0), int32(-1), []string{})
	if call.Err != nil {
		die("GetLayout: %v", call.Err)
	}
	if err := call.Store(&rev, &layout); err != nil {
		die("GetLayout decode: %v", err)
	}
	return parseLayout(layout)
}

func inspect(conn *dbus.Conn, name string, path dbus.ObjectPath) {
	o := conn.Object(name, path)
	var props map[string]dbus.Variant
	if err := o.Call(propsIface+".GetAll", 0, itemIface).Store(&props); err != nil {
		die("GetAll: %v", err)
	}
	for _, k := range []string{"Id", "Title", "Status", "Category", "ItemIsMenu", "Menu"} {
		if v, ok := props[k]; ok {
			fmt.Printf("prop %s=%v\n", k, v.Value())
		} else {
			fmt.Printf("prop %s=<missing>\n", k)
		}
	}
	if v, ok := props["IconPixmap"]; ok {
		if px, ok := v.Value().([][]any); ok && len(px) > 0 {
			w, h := px[0][0].(int32), px[0][1].(int32)
			b := px[0][2].([]byte)
			sum := sha256.Sum256(b)
			fmt.Printf("icon %dx%d bytes=%d sha=%s\n", w, h, len(b), hex.EncodeToString(sum[:])[:12])
		} else {
			fmt.Printf("icon <unparsed %T>\n", v.Value())
		}
	} else {
		fmt.Println("icon <missing>")
	}
	root := menuLayout(conn, name, path)
	for _, c := range root.children {
		if c.typ == "separator" {
			fmt.Println("menu ---")
			continue
		}
		fmt.Printf("menu %q enabled=%v visible=%v\n", c.label, c.enabled, c.visible)
	}
}

func click(conn *dbus.Conn, name string, path dbus.ObjectPath, label string) {
	root := menuLayout(conn, name, path)
	v, err := conn.Object(name, path).GetProperty(itemIface + ".Menu")
	if err != nil {
		die("Menu: %v", err)
	}
	for _, c := range root.children {
		if c.label == label {
			call := conn.Object(name, v.Value().(dbus.ObjectPath)).Call(menuIface+".Event", 0, c.id, "clicked", dbus.MakeVariant(""), uint32(0))
			if call.Err != nil {
				die("Event: %v", call.Err)
			}
			fmt.Printf("clicked %q\n", label)
			return
		}
	}
	die("no menu entry %q", label)
}
