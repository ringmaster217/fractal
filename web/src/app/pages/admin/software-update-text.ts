import { SoftwareUpdate_Blocker as Blocker } from '@gen/fractal/v1/software_update_pb';

/** Why the server cannot install a version itself, in words. */
export const BLOCKERS: Record<Blocker, string> = {
  [Blocker.BLOCKER_UNSPECIFIED]: '',
  [Blocker.NOT_A_RELEASE]: 'This is a development build, which does not update itself.',
  [Blocker.CONTAINER]: 'It runs in a container: pull the new image to update.',
  [Blocker.NO_SIGNING_KEY]:
    'This build cannot verify downloads, so it installs nothing. Update it by hand.',
  [Blocker.NOT_WRITABLE]:
    'The server may not write to the folder of its program. Update it by hand, or give it that right.',
};
