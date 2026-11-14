"""Compatibility entry point for the M21 responsive and interaction suite.

The old suite depended on an internal scroll viewport and the removed
readiness dashboard. M21 checks document scrolling, the fixed tabs, quota
coverage, touch targets, chart interaction and the same control workflows.
"""
import asyncio
from revamp_smoke import main

if __name__ == "__main__":
    asyncio.run(main())
