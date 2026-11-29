# Fractal Android client

Not scaffolded yet. The project will be created here with Android Studio, as one Gradle build containing:

- `core`: shared code, including the REST client generated from `../../api/openapi/fractal_v1.swagger.yaml`
- `app`: phone/tablet UI
- `tv`: Android TV UI

Playback uses Media3/ExoPlayer with the server's DASH manifests under `/media/`.

Tag releases as `android/vX.Y.Z`.
