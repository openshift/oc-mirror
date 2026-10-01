package helm

import (
	"github.com/openshift/oc-mirror/v2/internal/pkg/api/v2alpha1"
	clog "github.com/openshift/oc-mirror/v2/internal/pkg/log"
	"github.com/openshift/oc-mirror/v2/internal/pkg/mirror"
)

func New(log clog.PluggableLoggerInterface,
	config v2alpha1.ImageSetConfiguration,
	opts mirror.CopyOptions,
	indexDownloader indexDownloader,
	chartDownloader chartDownloader,
	httpClient webClient,
) CollectorInterface {
	lsc = &LocalStorageCollector{
		Log:     log,
		Config:  config,
		Opts:    opts,
		Helm:    NewHelmOptions(opts.SrcImage.TlsVerify),
		cleanup: func() {},
	}
	lsc.Log.Debug("helm.New opts.SrcImage.TlsVerify %t", opts.SrcImage.TlsVerify)

	if !opts.IsDiskToMirror() {
		wClient = httpClient

		lsc.Downloaders.indexDownloader = indexDownloader

		// The default downloader snapshots the Helm RepositoryConfig, so it must
		// be built in HelmImageCollector after the temporary repository file is
		// initialized. Keep an injected downloader as-is.
		lsc.Downloaders.chartDownloader = chartDownloader
	}

	return lsc
}
