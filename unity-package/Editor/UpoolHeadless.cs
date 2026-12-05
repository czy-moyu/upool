using System;
using UnityEditor;
using UnityEngine;

namespace Upool.Editor
{
    /// <summary>
    /// Helpers for editors that upool starts without a window (-batchmode).
    /// Nothing here runs in an editor you open yourself.
    /// </summary>
    [InitializeOnLoad]
    static class UpoolHeadless
    {
        const string FpsArg = "-upoolTargetFps";

        static readonly int s_TargetFps;

        static UpoolHeadless()
        {
            if (!Application.isBatchMode)
                return;

            // Nobody watches a headless editor, but screenshots would capture the
            // cyan placeholder Unity draws while a shader compiles asynchronously.
            ShaderUtil.allowAsyncCompilation = false;

            s_TargetFps = ReadIntArgument(FpsArg);
            if (s_TargetFps > 0)
                EditorApplication.playModeStateChanged += OnPlayModeStateChanged;
        }

        static void OnPlayModeStateChanged(PlayModeStateChange change)
        {
            // Without a display there is no vsync, so Play mode would spin as fast
            // as it can. Only fill in a cap when the game did not choose one.
            if (change == PlayModeStateChange.EnteredPlayMode && Application.targetFrameRate <= 0)
                Application.targetFrameRate = s_TargetFps;
        }

        static int ReadIntArgument(string name)
        {
            var args = Environment.GetCommandLineArgs();
            for (var i = 0; i < args.Length - 1; i++)
            {
                if (string.Equals(args[i], name, StringComparison.OrdinalIgnoreCase) && int.TryParse(args[i + 1], out var value))
                    return value;
            }
            return 0;
        }
    }
}
