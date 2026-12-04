import { createContext, useContext } from 'react';

/** The thread's working directories (absolute, longest first), so tool rows
 * can show commands and paths relative to them. */
export const WorkRootsContext = createContext<string[]>([]);

export const useWorkRoots = () => useContext(WorkRootsContext);
