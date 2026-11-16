# Mobile builds

Pong runs on Android and iOS through [gomobile](https://pkg.go.dev/golang.org/x/mobile)
wrapped by `ebitenmobile`, as described in the
[Ebitengine mobile docs](https://ebitengine.org/en/documents/mobile.html). The
game code is unchanged: `mobile/mobile.go` hands the regular `ebiten.Game` to
`mobile.SetGame`, and the generated view runs the loop — `ebiten.RunGame` is
never called on mobile.

```text
mobile/mobile.go        # bindable package: mobile.SetGame(pong.New())
cmd/pong/main.go        # desktop + wasm entry point (RunGame)
origin_mobile.go        # relay URL for android/ios: https://games.henzmiguel.dev
touch.go                # touch UI: tappable buttons, paddle dragging
```

## Distribution options

Three ways to get the game to a user, in increasing cost:

1. **Web/PWA (done)** — `https://games.henzmiguel.dev` in any browser; install
   it from Chrome (*Install app*) or iOS Safari (*Add to Home Screen*). No store,
   no signing, works on both platforms today.
2. **Android APK/AAB** — the `mobile` package plus `ebitenmobile bind -target
   android`, wrapped in a Gradle module and signed. Needs Android SDK+NDK (or CI
   with `android-actions/setup-android`) and, for Play, a Play account.
3. **iOS** — `ebitenmobile bind -target ios` requires macOS + Xcode, plus an
   Apple Developer account for TestFlight/App Store. Cannot be built on Linux.

Nothing under `android/` or an Xcode project exists yet: the repository ships
the bindable library (`mobile/`) and the instructions, not a packaged app.

## Touch controls

There is no keyboard on a phone, so every screen exposes its keys as buttons:

| Screen | Touch |
| --- | --- |
| Menu | tap a row (host, join, quick match, local 2P) |
| Join | on-screen keypad with `Del` and `Connect` |
| Connecting / waiting | tap `Cancel` |
| Playing | drag anywhere: the paddle centers on your finger (left half drives P1, right half P2 in local 2P) |
| Playing | tap `Menu` (top-right, the Esc equivalent) |
| Game over | tap `Rematch` or `Menu` |

The mouse is treated as a pointer, so the same code path works on desktop.

The game renders at a fixed 800×600 and is letterboxed into the view, so
**landscape is strongly recommended** — pin it in the app manifest rather than
making players rotate.

## Build the shared library

Enable Cgo (Android NDK / Xcode are required — this needs cgo) and install the
command at the version pinned in `go.mod`:

```bash
go install github.com/hajimehoshi/ebiten/v2/cmd/ebitenmobile@v2.10.6
```

### Android

Requires `ANDROID_HOME` (or `ANDROID_SDK_ROOT`) with an NDK and a JDK on `PATH`:

```bash
export ANDROID_HOME=$HOME/Android/Sdk
export PATH=$ANDROID_HOME/cmdline-tools/latest/bin:$ANDROID_HOME/platform-tools:$PATH

cd /path/to/games
ebitenmobile bind -target android -javapkg dev.henzmiguel -o pong.aar ./mobile
```

The AAR defines `dev.henzmiguel.mobile.EbitenView`. Put it in your app module's
`libs/` and reference it:

```gradle
dependencies {
    implementation files('libs/pong.aar')
    implementation 'androidx.appcompat:appcompat:1.7.0'
}
```

A minimal activity (Ebitengine ≥ 2.10 calls `go.Seq.setContext` itself, so the
old manual call is not needed):

```java
package dev.henzmiguel.pong;

import android.os.Bundle;
import androidx.appcompat.app.AppCompatActivity;
import dev.henzmiguel.mobile.EbitenView;

public class MainActivity extends AppCompatActivity {
    private EbitenView view;

    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        view = new EbitenView(this);
        setContentView(view);
    }

    @Override
    protected void onPause() {
        super.onPause();
        view.suspendGame();
    }

    @Override
    protected void onResume() {
        super.onResume();
        view.resumeGame();
    }
}
```

Manifest entries that matter for this game:

```xml
<uses-permission android:name="android.permission.INTERNET" />

<activity
    android:name=".MainActivity"
    android:exported="true"
    android:launchMode="singleTop"
    android:screenOrientation="sensorLandscape"
    android:configChanges="keyboard|keyboardHidden|orientation|screenLayout|screenSize|uiMode" />
```

`INTERNET` is required to reach the relay; `sensorLandscape` matches the 4:3
layout; `singleTop` is Ebitengine's recommendation (the docs warn that
recreating the activity breaks its state).

### iOS

On macOS, with Xcode installed:

```bash
ebitenmobile bind -target ios -o Pong.xcframework ./mobile
```

Add `Pong.xcframework` to the Xcode project and make the view controller
inherit from `MobileEbitenViewController` (`mobile` package name → `Mobile`),
calling `suspendGame`/`resumeGame` from `applicationWillResignActive` /
`applicationDidBecomeActive`, as the Ebitengine docs describe.

## Networking

Mobile builds default to the deployed relay and ignore the desktop
`localhost` default:

```
https://games.henzmiguel.dev/api/offer     (origin_mobile.go)
```

`PONG_RELAY` overrides it at runtime (e.g. `adb shell setprop` on a rooted
device, or an environment injected by the host app) to test against a local
`go run ./server`.

The relay reaches players over UDP with STUN, so the game needs no tunnel and
no extra permission on the device. Quick match works between a phone on mobile
data and a phone on wifi as long as the NAT on the relay's side allows it —
see the networking note in [README.md](README.md).

## Verifying the touch UI without a device

The UI is driven by the same pointer code on desktop, so it can be exercised
headlessly with Ebitengine's `exp/vmhost` driver (see the
`run-ebitengine-app-headless` skill shipped with Ebitengine). Copy the skill's
`_driver/main.go` into a scratch dir, inject touches in its input script, and
snapshot frames:

```go
d.guest.PressTouch(0, 400, 400)   // tap "[L] Local 2 players"
d.guest.AdvanceTicks(1)
d.guest.ReleaseTouch(0)
d.guest.AdvanceTicks(20)
d.guest.PressTouch(0, 150, 120)   // first finger drags P1
d.guest.PressTouch(1, 650, 480)   // second finger drags P2
d.guest.AdvanceTicks(3)
d.snapshot(0)
```

```bash
go run ./.vmdriver -pkg ./cmd/pong -ticks 5 -w 800 -h 600 -out /tmp/frame.png
```

`touch_test.go` covers the geometry (hit-testing, button layout, paddle
clamping) in a normal `go test ./...`.
