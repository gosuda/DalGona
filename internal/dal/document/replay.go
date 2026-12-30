package document

import "github.com/gosuda/marksani"

func ReplayLive(generation string, source []byte, options marksani.Options) ([]marksani.Patch, error) {
	return replay(generation, source, options, marksani.Stream.Preview)
}

func ReplayFinal(generation string, source []byte, options marksani.Options) ([]marksani.Patch, error) {
	return replay(generation, source, options, marksani.Stream.Finish)
}

func replay(generation string, source []byte, options marksani.Options, end func(marksani.Stream) error) ([]marksani.Patch, error) {
	store := newSourceStore()
	store.append(source)
	var patches []marksani.Patch
	stream := marksani.NewStream(generation, store, func(patch marksani.Patch) error {
		patches = append(patches, patch)
		return nil
	}, options)
	if err := stream.Feed(source); err != nil {
		return nil, err
	}
	if err := end(stream); err != nil {
		return nil, err
	}
	return patches, nil
}
