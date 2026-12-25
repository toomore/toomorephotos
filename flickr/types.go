// Package flickr holds the parts of the Flickr API responses this site uses.
//
// PhotosGetInfo is also the format of photos.info_json in the database, so its
// JSON names must stay as they are: a renamed or dropped field is lost from
// every photo at the next sync.
package flickr

import "encoding/json"

// Common is the status every response carries.
type Common struct {
	Stat    string `json:"stat"`
	Code    int64  `json:"code"`
	Message string `json:"message"`
}

// Content is Flickr's wrapper around a plain text value.
type Content struct {
	Content string `json:"_content"`
}

// Tag is one tag of a photo. Raw is the spelling the user typed.
type Tag struct {
	ID         string `json:"id"`
	Author     string `json:"author"`
	Authorname string `json:"authorname"`
	Content    string `json:"_content"`
	Raw        string `json:"raw"`
}

// Tags is the tag list of a photo.
type Tags struct {
	Tag []Tag `json:"tag"`
}

// URL is one link to a photo's pages on Flickr.
type URL struct {
	Type    string `json:"type"`
	Content string `json:"_content"`
}

// URLs is the link list of a photo.
type URLs struct {
	URL []URL `json:"url"`
}

// Place is one level of a photo's location.
type Place struct {
	Content string `json:"_content"`
	PlaceID string `json:"place_id"`
	Woeid   int64  `json:"woeid"`
}

// Location is where a photo was taken; empty strings when unknown.
type Location struct {
	Latitude      string `json:"latitude"`
	Longitude     string `json:"longitude"`
	Accuracy      string `json:"accuracy"`
	Context       string `json:"context"`
	PlaceID       string `json:"place_id"`
	Woeid         string `json:"woeid"`
	Neighbourhood Place  `json:"neighbourhood"`
	Locality      Place  `json:"locality"`
	County        Place  `json:"county"`
	Region        Place  `json:"region"`
	Country       Place  `json:"country"`
}

// Owner is the account a photo belongs to.
type Owner struct {
	Iconfarm   int64  `json:"iconfarm"`
	Iconserver string `json:"iconserver"`
	Location   string `json:"location"`
	Nsid       string `json:"nsid"`
	PathAlias  string `json:"path_alias"`
	Realname   string `json:"realname"`
	Username   string `json:"username"`
}

// Dates are a photo's dates as Flickr knows them. Taken is the scan or upload
// date for film; see db.ExtractTakenReal.
type Dates struct {
	Posted     string `json:"posted"`
	Taken      string `json:"taken"`
	Lastupdate string `json:"lastupdate"`
}

// PhotoInfo is the photo part of PhotosGetInfo.
type PhotoInfo struct {
	ID           string   `json:"id"`
	Dateuploaded string   `json:"dateuploaded"`
	License      string   `json:"license"`
	Media        string   `json:"media"`
	Orgformat    string   `json:"originalformat"`
	Orgsecret    string   `json:"originalsecret"`
	Secret       string   `json:"secret"`
	Server       string   `json:"server"`
	Views        string   `json:"views"`
	Farm         int64    `json:"farm"`
	Rotation     int64    `json:"rotation"`
	Comments     Content  `json:"comments"`
	Description  Content  `json:"description"`
	Title        Content  `json:"title"`
	Tags         Tags     `json:"tags"`
	Urls         URLs     `json:"urls"`
	Location     Location `json:"location"`
	Owner        Owner    `json:"owner"`
	Dates        Dates    `json:"dates"`
}

// PhotosGetInfo is the response of flickr.photos.getInfo.
type PhotosGetInfo struct {
	Photo PhotoInfo `json:"photo"`
	Common
}

// Photo is one entry of a search result.
type Photo struct {
	ID       string `json:"id"`
	Owner    string `json:"owner"`
	Title    string `json:"title"`
	Secret   string `json:"secret"`
	Server   string `json:"server"`
	Farm     int64  `json:"farm"`
	Ispublic int64  `json:"ispublic"`
	Isfriend int64  `json:"isfriend"`
	Isfamily int64  `json:"isfamily"`
}

// PhotosSearch is one page of flickr.photos.search.
type PhotosSearch struct {
	Photos struct {
		Page  int     `json:"page"`
		Pages int     `json:"pages"`
		Photo []Photo `json:"photo"`
	} `json:"photos"`
	Common
}

// PhotoSize is one available rendition of a photo. Flickr sends the dimensions
// as numbers or strings.
type PhotoSize struct {
	Label  string      `json:"label"`
	Width  json.Number `json:"width"`
	Height json.Number `json:"height"`
	Source string      `json:"source"`
}

// PhotoSizes is the response of flickr.photos.getSizes.
type PhotoSizes struct {
	Sizes struct {
		Candownload int64       `json:"candownload"`
		Size        []PhotoSize `json:"size"`
	} `json:"sizes"`
	Common
}

// License is a license a photo can have.
type License struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	URL  string `json:"url"`
}

// PhotosLicenses is the response of flickr.photos.licenses.getInfo.
type PhotosLicenses struct {
	Licenses struct {
		License []License `json:"license"`
	} `json:"licenses"`
	Common
}
