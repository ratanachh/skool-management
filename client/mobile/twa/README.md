# Skool Android TWA (`client/mobile/twa`)

Local-only Android Trusted Web Activity (TWA) wrapper for `client/web` (INC2-23), built with `com.google.androidbrowserhelper:androidbrowserhelper` and a Bubblewrap-compatible `twa-manifest.json`.

No signing keys, keystores, APKs, or AABs are committed to git. No Google Play account, track, or upload is used in Increment 2.

## Prerequisites

- JDK 17+ (`java`, `keytool`)
- Android SDK (`ANDROID_HOME`, e.g. `~/Library/Android/sdk` with `platform-tools` and `build-tools`)

## Local Debug Build (APK)

```sh
cd client/mobile/twa
ANDROID_HOME="${ANDROID_HOME:-$HOME/Library/Android/sdk}" ./gradlew assembleDebug
```

Output APK: `app/build/outputs/apk/debug/app-debug.apk` (package `com.skool.app.debug`).

## Local QA Install via USB Port Forwarding (`localhost`)

1. Start `client/web` locally on port `3000` (e.g. `make -C client/web dev` or `go run ./cmd/web`).
2. Connect an Android phone with **USB Debugging** enabled, then verify `adb` sees it:
   ```sh
   adb devices
   ```
3. Forward `localhost:3000` from the Android phone to your workstation:
   ```sh
   adb reverse tcp:3000 tcp:3000
   ```
4. Install the debug APK:
   ```sh
   adb install -r app/build/outputs/apk/debug/app-debug.apk
   ```
5. Open **School** on the phone. It launches `http://localhost:3000/`.
   - Note: Android Digital Asset Links (`/.well-known/assetlinks.json`) only removes the browser URL bar over a public `https://` origin (O1). Over `http://localhost:3000`, Chrome falls back to Custom Tabs as configured in `AndroidManifest.xml`.

## Testing `/.well-known/assetlinks.json` Locally

Generate a local-only keystore (never commit `*.keystore`, `*.jks`, or `keystore.properties`):

```sh
keytool -genkeypair -v -keystore android.keystore -alias android \
  -keyalg RSA -keysize 2048 -validity 10000
keytool -list -v -keystore android.keystore -alias android | grep SHA256
```

Set the environment variables on `client/web`:

```sh
export TWA_PACKAGE_NAME=com.skool.app
export TWA_SHA256_FINGERPRINT="<SHA256-FROM-KEYTOOL>"
```

With both set, `GET /.well-known/assetlinks.json` returns `200 OK` with `application/json`. With either unset, it returns `404 Not Found`.

## Building for a Public Domain (When O1/O2 Exist)

```sh
ANDROID_HOME="${ANDROID_HOME:-$HOME/Library/Android/sdk}" \
  ./gradlew bundleRelease -PTWA_SCHEME=https -PTWA_HOST=app.example.com
```
