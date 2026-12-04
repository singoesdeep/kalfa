#!/usr/bin/env node
import { buildProgram, fail } from './program.js';

buildProgram()
  .parseAsync(process.argv)
  .catch((err: Error) => fail(err.message));
