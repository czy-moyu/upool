# upool Headless Helpers

Optional Unity package for [upool](https://github.com/czy-moyu/upool). Add it with `upool init --with-package`, or add this line to `Packages/manifest.json`:

```json
"io.github.czy-moyu.upool": "https://github.com/czy-moyu/upool.git?path=/unity-package"
```

In editors upool starts headless (`-batchmode`) it:

- compiles shaders synchronously, so the first screenshot is not a cyan placeholder;
- caps the Play mode frame rate at the project's `targetFps` (default 60) when the game sets none, instead of letting it run at hundreds of frames per second.

It does nothing in editors you open yourself, and adds no runtime code to builds.
