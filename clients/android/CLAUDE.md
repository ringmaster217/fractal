# clients/android/

Android phone and TV client, not scaffolded yet (see README.md).

- Generate the REST client from `../../api/openapi/fractal_v1.swagger.yaml` in the Gradle build. Don't commit hand-written API models.
- JSON: `int64` fields are strings, names are lowerCamelCase, and zero values are always present.
- Media: DASH manifests and CMAF segments under `/media/`, played with Media3/ExoPlayer.
